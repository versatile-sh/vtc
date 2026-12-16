//go:build linux

package gitrepo

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type stamp struct {
	format string
	size   int64
	mtime  int64
	ctime  int64
	ino    uint64
	dev    uint64
	mode   uint32
}

type cached struct {
	at    stamp
	sha   []byte
	since time.Time
}

var hashed = struct {
	sync.Mutex
	by     map[string]cached
	loaded map[string]bool
	added  bool
}{by: map[string]cached{}, loaded: map[string]bool{}}

func stampOf(format string, fi os.FileInfo) (stamp, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return stamp{}, false
	}
	return stamp{format, st.Size, st.Mtim.Nano(), st.Ctim.Nano(), st.Ino, st.Dev, st.Mode}, true
}

func remembered(file string, at stamp) ([]byte, bool) {
	hashed.Lock()
	c, ok := hashed.by[file]
	hashed.Unlock()
	if !ok || c.at != at {
		return nil, false
	}
	limit := c.since.Add(-racyWindow).UnixNano()
	if at.mtime > limit || at.ctime > limit {
		return nil, false
	}
	return c.sha, true
}

func remember(file string, at stamp, sha []byte, since time.Time) {
	if since.IsZero() {
		return
	}
	hashed.Lock()
	if c, ok := hashed.by[file]; !ok || c.at != at || !bytes.Equal(c.sha, sha) {
		hashed.added = true
	}
	hashed.by[file] = cached{at, sha, since}
	hashed.Unlock()
}

func loadHashes(file, top string) {
	hashed.Lock()
	defer hashed.Unlock()
	if file == "" || hashed.loaded[file] {
		return
	}
	hashed.loaded[file] = true
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 10 {
			continue
		}
		size, e1 := strconv.ParseInt(f[2], 10, 64)
		mtime, e2 := strconv.ParseInt(f[3], 10, 64)
		ctime, e3 := strconv.ParseInt(f[4], 10, 64)
		ino, e4 := strconv.ParseUint(f[5], 10, 64)
		dev, e5 := strconv.ParseUint(f[6], 10, 64)
		mode, e6 := strconv.ParseUint(f[7], 10, 32)
		since, e7 := strconv.ParseInt(f[8], 10, 64)
		sha, e8 := hex.DecodeString(f[9])
		if format, known := formats[f[1]]; errors.Join(e1, e2, e3, e4, e5, e6, e7, e8) != nil || !known || len(sha) != format.size {
			continue
		}
		path := filepath.Join(top, filepath.FromSlash(f[0]))
		if _, seen := hashed.by[path]; !seen {
			at := stamp{format: f[1], size: size, mtime: mtime, ctime: ctime, ino: ino, dev: dev, mode: uint32(mode)}
			hashed.by[path] = cached{at, sha, time.Unix(0, since)}
		}
	}
}

func saveHashes(file, top string, paths []string, now time.Time) {
	hashed.Lock()
	if file == "" || !hashed.added {
		hashed.Unlock()
		return
	}
	hashed.added = false
	var b bytes.Buffer
	var line []byte
	for _, p := range paths {
		c, ok := hashed.by[filepath.Join(top, filepath.FromSlash(p))]
		if !ok || strings.ContainsAny(p, "\t\n") {
			continue
		}
		a := c.at
		line = append(append(append(line[:0], p...), '\t'), a.format...)
		for _, n := range [...]int64{a.size, a.mtime, a.ctime} {
			line = strconv.AppendInt(append(line, '\t'), n, 10)
		}
		for _, n := range [...]uint64{a.ino, a.dev, uint64(a.mode)} {
			line = strconv.AppendUint(append(line, '\t'), n, 10)
		}
		line = strconv.AppendInt(append(line, '\t'), c.since.UnixNano(), 10)
		line = hex.AppendEncode(append(line, '\t'), c.sha)
		b.Write(append(line, '\n'))
	}
	hashed.Unlock()
	if os.MkdirAll(filepath.Dir(file), 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "tmp-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b.Bytes())
	if tmp.Close() != nil || werr != nil || os.Rename(tmp.Name(), file) != nil {
		_ = os.Remove(tmp.Name())
	}
	pruneHashes(filepath.Dir(file), now)
}

const (
	keptHashFiles = 64
	hashFileAge   = 30 * 24 * time.Hour
	tmpHashAge    = time.Hour
)

func pruneHashes(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type aged struct {
		path string
		at   time.Time
	}
	var kept []aged
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		path, at := filepath.Join(dir, e.Name()), info.ModTime()
		switch {
		case strings.HasPrefix(e.Name(), "tmp-"):
			if now.Sub(at) > tmpHashAge {
				_ = os.Remove(path)
			}
		case now.Sub(at) > hashFileAge:
			_ = os.Remove(path)
		default:
			kept = append(kept, aged{path, at})
		}
	}
	slices.SortFunc(kept, func(a, b aged) int { return b.at.Compare(a.at) })
	for _, k := range kept[min(len(kept), keptHashFiles):] {
		_ = os.Remove(k.path)
	}
}
