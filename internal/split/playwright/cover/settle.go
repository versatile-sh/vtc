package cover

import (
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const maxSettleEntries = 300_000

type tree struct {
	root   string
	loaded bool
	byBase map[string][]string
	memo   map[string][]string
	inside map[string]bool
	prefix string
}

func (t *tree) files() map[string][]string {
	if t.loaded {
		return t.byBase
	}
	t.loaded = true
	t.byBase = map[string][]string{}
	top, err := os.OpenRoot(t.root)
	if err != nil {
		return t.byBase
	}
	defer func() { _ = top.Close() }()
	seen := 0
	_ = fs.WalkDir(top.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fs.SkipDir
		}
		if seen++; seen > maxSettleEntries {
			t.byBase = map[string][]string{}
			return fs.SkipAll
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || n == ".git" || n == ".shinsoku" {
				return fs.SkipDir
			}
			return nil
		}
		t.byBase[path.Base(p)] = append(t.byBase[path.Base(p)], p)
		return nil
	})
	return t.byBase
}

func (t *tree) candidates(id string) []string {
	var found []string
	for _, p := range t.files()[path.Base(id)] {
		if p == id || strings.HasSuffix(p, "/"+id) {
			found = append(found, p)
		}
	}
	return found
}

func (t *tree) exists(id string) bool {
	_, err := os.Lstat(filepath.Join(t.root, filepath.FromSlash(id)))
	return err == nil
}

func (t *tree) bundlerDir(inside map[string]bool) {
	t.inside = inside
	prefixes := map[string]bool{}
	for id := range inside {
		if t.exists(id) {
			continue
		}
		if found := t.candidates(id); len(found) == 1 {
			prefixes[strings.TrimSuffix(found[0], id)] = true
		}
	}
	if len(prefixes) == 1 {
		for p := range prefixes {
			t.prefix = p
		}
	}
}

func (t *tree) resolve(id string) []string {
	if got, ok := t.memo[id]; ok {
		return got
	}
	out := []string{id}
	if !t.exists(id) {
		if found := t.candidates(id); len(found) > 0 {
			out = found
			if t.prefix != "" && t.inside[id] && slices.Contains(found, t.prefix+id) {
				out = []string{t.prefix + id}
			}
		}
	}
	t.memo[id] = out
	return out
}

func (t *tree) settle(ids []string) []string {
	set := map[string]bool{}
	for _, id := range ids {
		for _, p := range t.resolve(id) {
			set[p] = true
		}
	}
	for p := range maps.Clone(set) {
		if pkg, _, ok := strings.Cut(p, "/dist/"); ok {
			if fi, err := os.Stat(filepath.Join(t.root, filepath.FromSlash(pkg), "src")); err == nil && fi.IsDir() {
				set[pkg+"/src/"] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}
