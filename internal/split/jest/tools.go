package jest

import (
	"encoding/json"
	"errors"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/core/cache"
)

var (
	relativeName   = regexp.MustCompile("[\"'`](\\.\\.?/[^\"'`\n]+)[\"'`]")
	toolExtensions = []string{"", ".js", ".cjs", ".mjs", ".json", ".ts", ".cts", "/index.js"}
	ambientType    = regexp.MustCompile(`(?m)\bdeclare\s+(?:global|module)\b|^\s*///\s*<reference`)
	moduleSyntax   = regexp.MustCompile(`(?m)^\s*(?:import|export)\b`)
)

func walkProject(root string, visit func(rel string) error) error {
	return filepath.WalkDir(root, func(f string, d iofs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == ".vtc"):
			return filepath.SkipDir
		case !d.Type().IsRegular():
			return nil
		}
		rel, err := filepath.Rel(root, f)
		if err != nil {
			return err
		}
		return visit(filepath.ToSlash(rel))
	})
}

func (p Project) toolParts(root string) (inside, outside []string, err error) {
	var queue []string
	err = walkProject(root, func(rel string) error {
		if babelFile.MatchString(path.Base(rel)) || rel == "package.json" {
			queue = append(queue, rel)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	add := func(dir, name string) {
		rel := partFile(root, path.Join(dir, name))
		if rel == "" || vendored(rel) || slices.Contains(inside, rel) || slices.Contains(outside, rel) {
			return
		}
		queue = append(queue, rel)
		if filepath.IsLocal(filepath.FromSlash(rel)) {
			inside = append(inside, rel)
		} else {
			outside = append(outside, rel)
		}
	}
	for _, name := range relativeIn(p.Transform) {
		add("", name)
	}
	for len(queue) > 0 {
		rel := queue[0]
		queue = queue[1:]
		if source(rel) && !babelFile.MatchString(path.Base(rel)) {
			continue
		}
		raw, err := readIn(root, rel)
		if err != nil {
			return nil, nil, err
		}
		if rel == "package.json" && !strings.Contains(string(raw), `"babel"`) {
			continue
		}
		for _, m := range relativeName.FindAllStringSubmatch(string(raw), -1) {
			add(path.Dir(rel), m[1])
		}
	}
	return inside, outside, nil
}

func readIn(root, rel string) ([]byte, error) {
	f := filepath.Join(root, filepath.FromSlash(rel))
	return iofs.ReadFile(os.DirFS(filepath.Dir(f)), filepath.Base(f))
}

func partFile(root, rel string) string {
	for _, ext := range toolExtensions {
		f := filepath.Join(root, filepath.FromSlash(rel+ext))
		if info, err := iofs.Stat(os.DirFS(filepath.Dir(f)), filepath.Base(f)); err == nil && info.Mode().IsRegular() {
			return rel + ext
		}
	}
	return ""
}

func relativeIn(transform json.RawMessage) []string {
	var decoded [][]any
	if json.Unmarshal(transform, &decoded) != nil {
		return nil
	}
	var out []string
	for _, entry := range decoded {
		for _, options := range entry[min(2, len(entry)):] {
			walkStrings(options, func(s string) {
				if s = strings.TrimPrefix(s, "<rootDir>/"); s != "" && !strings.ContainsAny(s, "\n\\") && !filepath.IsAbs(s) {
					out = append(out, s)
				}
			})
		}
	}
	return out
}

func (p Project) typed() bool { return strings.Contains(string(p.Transform), "ts-jest") }

func ambient(rel string, raw []byte) bool {
	return strings.Contains(path.Ext(rel), "ts") && (!moduleSyntax.Match(raw) || ambientType.Match(raw))
}

// Ambient names the first of files whose types count in every test file, because ts-jest checks the types and the file declares
// global ones; "" when none does. A file that cannot be read counts.
func (p Project) Ambient(root string, files []string) string {
	if !p.typed() {
		return ""
	}
	for _, rel := range files {
		raw, err := readIn(root, rel)
		if strings.Contains(path.Ext(rel), "ts") && err != nil || err == nil && ambient(rel, raw) {
			return rel
		}
	}
	return ""
}

func (p Project) ambientTypes(root string) (string, error) {
	if !p.typed() {
		return "", nil
	}
	var found []cache.File
	err := walkProject(root, func(rel string) error {
		if !strings.Contains(path.Ext(rel), "ts") {
			return nil
		}
		raw, err := readIn(root, rel)
		if errors.Is(err, iofs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if ambient(rel, raw) {
			found = append(found, cache.File{Path: rel, Digest: cache.Digest(raw)})
		}
		return nil
	})
	return digestFiles(found), err
}
