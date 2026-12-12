package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/split/gotest/gocache"
)

const listSettled = 2 * time.Second

func (c goCLI) list(ctx context.Context, dir, name string, args []string) ([]byte, error) {
	key, stamps, racy, ok := c.listKey(ctx, dir, name, args)
	if !ok {
		return c.cli.Run(ctx, dir, name, args...)
	}
	file := filepath.Join(c.cache, "shinsoku", "golist", key)
	if data, err := os.ReadFile(filepath.Clean(file)); err == nil {
		if out, hit := cachedList(data, stamps); hit {
			return out, nil
		}
	}
	out, err := c.cli.Run(ctx, dir, name, args...)
	if err == nil {
		writeListCache(file, stamps, racy, out)
	}
	return out, err
}

func cachedList(data []byte, stamps string) ([]byte, bool) {
	head, rest, found := bytes.Cut(data, []byte("\n"))
	if !found || string(head) != stamps {
		return nil, false
	}
	line, out, found := bytes.Cut(rest, []byte("\n"))
	var racy [][2]string
	if !found || json.Unmarshal(line, &racy) != nil {
		return nil, false
	}
	for _, r := range racy {
		if contentOf(r[0]) != r[1] {
			return nil, false
		}
	}
	return out, true
}

func (c goCLI) listKey(ctx context.Context, dir, name string, args []string) (key, stamps string, racy [][2]string, ok bool) {
	if !gocache.Supported || name != "go" || len(args) < 2 || args[0] != "list" || !plainListArgs(args[1:]) {
		return "", "", nil, false
	}
	env := Env{Dir: dir, Environ: c.cli.Environ, Cache: c.cache}
	envKey, cacheable := goEnvKey(env, nil)
	if !cacheable {
		return "", "", nil, false
	}
	out, err := goEnvOutput(context.WithValue(ctx, goEnvMemoKey{}, (*goEnvMemo)(nil)), env, nil)
	var vars map[string]string
	if err != nil || json.Unmarshal(out, &vars) != nil {
		return "", "", nil, false
	}
	if w := vars["GOWORK"]; (w != "" && w != "off") || vars["GOMOD"] == "" || vars["GOMOD"] == os.DevNull || !plainListArgs(strings.Fields(vars["GOFLAGS"])) || strings.ContainsAny(vars["GOFLAGS"], `'"`) {
		return "", "", nil, false
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "env %s\ndir %q\nargs %q\n", envKey, dir, args)
	key = hex.EncodeToString(sum.Sum(nil))
	if localReplace(vars["GOMOD"]) {
		return "", "", nil, false
	}
	root := filepath.Dir(vars["GOMOD"])
	files := []string{vars["GOMOD"], filepath.Join(root, "go.sum"), filepath.Join(root, "vendor", "modules.txt"), vars["GOMODCACHE"]}
	walked, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", nil, false
	}
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	stamp := gocache.Stamp
	if c.stamp != nil {
		stamp = c.stamp
	}
	lines, racy, ok := stampTree(walked, append(files, dir), stamp, now().Add(-listSettled))
	if !ok {
		return "", "", nil, false
	}
	digest := sha256.Sum256([]byte(lines))
	return key, hex.EncodeToString(digest[:]), racy, true
}

var sourceListFields = map[string]bool{"ImportPath": true, "Dir": true, "Name": true, "TestGoFiles": true, "XTestGoFiles": true}

func sourceFields(list string) bool {
	for f := range strings.SplitSeq(list, ",") {
		if !sourceListFields[f] {
			return false
		}
	}
	return true
}

func plainListArgs(words []string) bool {
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") {
			if !relativePattern(w) {
				return false
			}
			continue
		}
		flag, value, hasValue := strings.Cut(strings.TrimLeft(w, "-"), "=")
		switch flag {
		case "race", "msan", "asan":
		case "tags", "mod":
			if !hasValue {
				i++
			}
		case "json":
			if !hasValue || !sourceFields(value) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func localReplace(gomod string) bool {
	data, err := os.ReadFile(filepath.Clean(gomod))
	if err != nil {
		return true
	}
	for _, target := range strings.Split(string(data), "=>")[1:] {
		t := strings.TrimSpace(target)
		if strings.HasPrefix(t, ".") || strings.HasPrefix(t, "/") || strings.HasPrefix(t, `\`) || (len(t) > 1 && t[1] == ':') {
			return true
		}
	}
	return false
}

func relativePattern(p string) bool {
	if p != "." && !strings.HasPrefix(p, "./") {
		return false
	}
	base := strings.TrimSuffix(strings.TrimSuffix(p, "/..."), "...")
	return !slices.Contains(strings.Split(filepath.ToSlash(base), "/"), "..") && !strings.Contains(base, "...")
}

func stampTree(dir string, files []string, stamp func(string) (string, time.Time, bool), since time.Time) (string, [][2]string, bool) {
	var b strings.Builder
	var racy [][2]string
	var quoted []byte
	add := func(path string, data []byte) bool {
		st, changed, ok := stamp(path)
		if !ok {
			return false
		}
		if !changed.Before(since) {
			content := ""
			if data != nil {
				content = fileContent(data)
			} else {
				content = contentOf(path)
			}
			racy = append(racy, [2]string{path, content})
		}
		quoted = strconv.AppendQuote(quoted[:0], path)
		quoted = append(quoted, ' ')
		b.Write(quoted)
		b.WriteString(st)
		b.WriteByte('\n')
		return true
	}
	for _, f := range files {
		if f != "" && !add(f, nil) {
			return "", nil, false
		}
	}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && skippedByGo(d.Name()) {
				return filepath.SkipDir
			}
			if !add(path, nil) {
				return fs.ErrInvalid
			}
			return nil
		}
		if d.Name() == "go.mod" {
			if !add(path, nil) {
				return fs.ErrInvalid
			}
		}
		if strings.HasSuffix(d.Name(), ".go") {
			data, err := readGoFile(path)
			if err != nil || embedsIn(data) || !add(path, data) {
				return fs.ErrInvalid
			}
		}
		return nil
	})
	if err != nil {
		return "", nil, false
	}
	return b.String(), racy, true
}

func contentOf(path string) string {
	if entries, err := os.ReadDir(path); err == nil {
		sum := sha256.New()
		var line []byte
		for _, e := range entries {
			line = strconv.AppendQuote(line[:0], e.Name())
			line = append(line, ' ')
			line = strconv.AppendUint(line, uint64(e.Type()), 8)
			line = append(line, '\n')
			sum.Write(line)
		}
		return "dir " + hex.EncodeToString(sum.Sum(nil))
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return "absent"
	}
	return fileContent(data)
}

func fileContent(data []byte) string {
	digest := sha256.Sum256(data)
	return "file " + hex.EncodeToString(digest[:])
}

func readGoFile(path string) ([]byte, error) {
	return os.ReadFile(filepath.Clean(path))
}

func embedsIn(data []byte) bool {
	return bytes.Contains(data, []byte(`"embed"`)) && bytes.Contains(data, []byte("//go:embed"))
}

func skippedByGo(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata"
}

func writeListCache(file, stamps string, racy [][2]string, out []byte) {
	line, err := json.Marshal(racy)
	if err != nil || os.MkdirAll(filepath.Dir(file), 0o750) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "tmp-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(slices.Concat([]byte(stamps+"\n"), line, []byte("\n"), out))
	if tmp.Close() != nil || werr != nil || os.Rename(tmp.Name(), file) != nil {
		_ = os.Remove(tmp.Name())
	}
}
