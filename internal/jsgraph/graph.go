// Package jsgraph builds the import graph of a JS or TS project and the tests a change reaches, failing closed;
// browser specs reach the app through no import, so a change under Config.AppRoots that no test imports runs all.
package jsgraph

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Graph is the resolved import graph of one project.
type Graph struct {
	root    string
	alias   string
	s       settings
	files   []string
	index   map[string]int
	deps    [][]int
	rdeps   [][]int
	scanned []bool
	taint   []string
	outside [][]string
	behind  map[int]bool
	configs map[string]bool
	known   []string
	leaves  bool
	shared  []string
	whole   bool
}

// Build walks the roots under root, scans and resolves every module and returns the graph.
func Build(root string, cfg Config) (*Graph, error) {
	given, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.EvalSymlinks(given)
	if err != nil {
		return nil, fmt.Errorf("jsgraph: root: %w", err)
	}
	s, err := cfg.settle(abs)
	if err != nil {
		return nil, err
	}
	var start time.Time
	if cfg.Now != nil {
		start = cfg.Now()
	}
	g := &Graph{root: abs, alias: given, s: s, index: map[string]int{}, behind: map[int]bool{}}
	sources, tsconfigs, err := g.walk()
	if err != nil {
		return nil, err
	}
	if len(s.tsconfigs) > 0 {
		tsconfigs = nil
		for _, t := range s.tsconfigs {
			tsconfigs = append(tsconfigs, filepath.Join(abs, filepath.FromSlash(t)))
		}
	}
	r := newResolver(abs, s)
	if err := r.loadTSConfigs(tsconfigs); err != nil {
		return nil, err
	}
	for _, f := range s.global {
		if p := filepath.Join(abs, filepath.FromSlash(f)); isSource(f) && r.kind(p) == entryFile {
			sources = append(sources, p)
		}
	}
	var pending []int
	for _, f := range sources {
		if id, isNew := g.node(f); isNew {
			pending = append(pending, id)
		}
	}
	st := openStore(s.cacheDir, abs, start)
	for len(pending) > 0 {
		if pending, err = g.expand(st, r, pending); err != nil {
			return nil, err
		}
	}
	st.save()
	g.configs = r.configs
	g.finish()
	g.share(r)
	return g, nil
}

func (g *Graph) relOf(abs string) string {
	rel, err := filepath.Rel(g.root, abs)
	if err != nil {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

func (g *Graph) ancestors() []string {
	var out []string
	for d := g.root; ; d = filepath.Dir(d) {
		list, _ := os.ReadDir(d)
		top := false
		for _, e := range list {
			top = top || e.Name() == ".git"
			if !e.IsDir() && (isToolConfig(e.Name()) || isLockfile(e.Name())) {
				out = append(out, filepath.Join(d, e.Name()))
			}
		}
		if top || filepath.Dir(d) == d {
			return out
		}
	}
}

func (g *Graph) share(r *resolver) {
	set := map[string]bool{}
	for _, p := range slices.Concat(g.known, g.ancestors()) {
		set[g.relOf(p)] = true
	}
	for rel := range g.configs {
		set[rel] = true
	}
	for dir, v := range r.pkgs {
		if v != nil && !r.vendored(dir) {
			set[g.relOf(filepath.Join(dir, "package.json"))] = true
		}
	}
	var seeds []int
	for _, f := range g.s.global {
		if id, ok := g.index[f]; ok {
			seeds = append(seeds, id)
		} else if fileExists(filepath.Join(g.root, filepath.FromSlash(f))) {
			set[f] = true
		}
	}
	for id, f := range g.files {
		if slices.Contains(strings.Split(f, "/"), "__mocks__") {
			seeds = append(seeds, id)
		}
	}
	g.whole = true
	for id, in := range g.closure(seeds, g.deps) {
		if in {
			set[g.files[id]] = true
			g.whole = g.whole && g.taint[id] == ""
		}
	}
	locked := false
	for rel := range set {
		locked = locked || slices.Contains(pinFiles, path.Base(rel))
	}
	g.whole = g.whole && (locked || !g.leaves)
	g.shared = slices.Sorted(maps.Keys(set))
}

func (g *Graph) walk() ([]string, []string, error) {
	var sources, tsconfigs []string
	for _, root := range g.s.roots {
		base := filepath.Join(g.root, filepath.FromSlash(root))
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != base && slices.Contains(g.s.skip, d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			switch {
			case !d.Type().IsRegular():
			case isToolConfig(d.Name()) || isLockfile(d.Name()):
				g.known = append(g.known, p)
				if d.Name() == "tsconfig.json" || d.Name() == "jsconfig.json" {
					tsconfigs = append(tsconfigs, p)
				}
			case d.Name() == "tsconfig.json" || d.Name() == "jsconfig.json":
				tsconfigs = append(tsconfigs, p)
			case isSource(d.Name()):
				sources = append(sources, p)
			}
			return nil
		})
		if err != nil {
			return nil, nil, fmt.Errorf("jsgraph: walk %s: %w", root, err)
		}
	}
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		if p := filepath.Join(g.root, name); fileExists(p) {
			tsconfigs = append(tsconfigs, p)
		}
	}
	slices.Sort(tsconfigs)
	return sources, slices.Compact(tsconfigs), nil
}

func fileExists(p string) bool {
	fi, err := fs.Stat(os.DirFS(filepath.Dir(p)), filepath.Base(p))
	return err == nil && fi.Mode().IsRegular()
}

func (g *Graph) node(abs string) (int, bool) {
	rel, err := filepath.Rel(g.root, abs)
	if err != nil {
		rel = abs
	}
	rel = filepath.ToSlash(rel)
	if id, ok := g.index[rel]; ok {
		return id, false
	}
	id := len(g.files)
	g.index[rel] = id
	g.files = append(g.files, rel)
	g.deps = append(g.deps, nil)
	g.scanned = append(g.scanned, false)
	g.outside = append(g.outside, nil)
	taint := ""
	if g.s.opaqueExt(rel) {
		taint = "module " + rel + " is not JavaScript or TypeScript"
	}
	g.taint = append(g.taint, taint)
	return id, true
}

func (g *Graph) abs(id int) string {
	return filepath.Join(g.root, filepath.FromSlash(g.files[id]))
}

func (g *Graph) expand(st *store, r *resolver, pending []int) ([]int, error) {
	paths := make([]string, len(pending))
	for i, id := range pending {
		paths[i] = g.abs(id)
	}
	results, err := st.scanAll(paths)
	if err != nil {
		return nil, fmt.Errorf("jsgraph: scan: %w", err)
	}
	var next []int
	for i, id := range pending {
		g.scanned[id] = true
		if results[i].Opaque != "" && g.taint[id] == "" {
			g.taint[id] = results[i].Opaque
		}
		for _, rf := range results[i].Refs {
			res := r.resolve(paths[i], rf)
			g.leaves = g.leaves || strings.HasPrefix(res.pkg, "pkg:") || strings.HasPrefix(res.pkg, "file:")
			if res.pkg != "" && rf.Kind != kindTypes {
				g.outside[id] = append(g.outside[id], res.pkg)
			}
			if res.unresolved {
				if g.taint[id] == "" {
					g.taint[id] = fmt.Sprintf("unresolved import %q", rf.Spec)
				}
				continue
			}
			for _, f := range res.files {
				next = g.link(r, id, f, next)
				if m := r.file(filepath.Join(filepath.Dir(f), "__mocks__", filepath.Base(f))); len(m) > 0 {
					next = g.link(r, id, m[0], next)
				}
			}
		}
	}
	return next, nil
}

func (g *Graph) link(r *resolver, from int, f string, next []int) []int {
	to, isNew := g.node(f)
	g.deps[from] = append(g.deps[from], to)
	if real := r.real(f); real != f {
		if isNew {
			g.scanned[to], g.behind[to] = true, r.realDir(filepath.Dir(f)) != filepath.Dir(f)
			return g.link(r, to, real, next)
		}
		return next
	}
	if isNew && isSource(f) && !r.vendored(f) && r.kind(f) == entryFile {
		next = append(next, to)
	}
	return next
}

func (g *Graph) finish() {
	g.rdeps = make([][]int, len(g.files))
	for from, list := range g.deps {
		slices.Sort(list)
		list = slices.Compact(list)
		g.deps[from] = list
		for _, to := range list {
			g.rdeps[to] = append(g.rdeps[to], from)
		}
	}
}

func (g *Graph) closure(seeds []int, edges [][]int) []bool {
	seen := make([]bool, len(g.files))
	queue := slices.Clone(seeds)
	for _, id := range seeds {
		seen[id] = true
	}
	for len(queue) > 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, n := range edges[id] {
			if !seen[n] {
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	return seen
}

func (g *Graph) rel(p string) string {
	native := filepath.FromSlash(p)
	if filepath.IsAbs(native) {
		for _, base := range []string{g.root, g.alias} {
			if rel, err := filepath.Rel(base, native); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return filepath.ToSlash(rel)
			}
		}
		if real, err := filepath.EvalSymlinks(native); err == nil {
			native = real
		}
		if rel, err := filepath.Rel(g.root, native); err == nil {
			return filepath.ToSlash(rel)
		}
	}
	return path.Clean(filepath.ToSlash(p))
}

// Names reports whether any scanned source names one of the files at the paths rels, by base name or relative path, or globs markdown.
func (g *Graph) Names(rels []string) bool {
	var needles []string
	for _, rel := range rels {
		rel = g.rel(rel)
		needles = append(needles, path.Base(rel), rel)
	}
	for id, ok := range g.scanned {
		if !ok || slices.Contains(strings.Split(g.files[id], "/"), "node_modules") {
			continue
		}
		data, err := os.ReadFile(filepath.Clean(g.abs(id)))
		if err != nil {
			return true
		}
		text := string(data)
		if strings.Contains(text, "import.meta.glob") && strings.Contains(text, ".md") {
			return true
		}
		for _, n := range needles {
			if strings.Contains(text, n) {
				return true
			}
		}
	}
	return false
}

type verdict struct {
	seeds  []int
	direct map[string]bool
	live   bool
	reason string
	all    bool
}

func (g *Graph) classify(changed []string) verdict {
	v := verdict{direct: map[string]bool{}}
	for _, c := range changed {
		rel := g.rel(c)
		if g.s.ignored(rel) {
			continue
		}
		if reason := g.globalReason(rel); reason != "" {
			v.reason = reason
			v.all = true
			return v
		}
		if id, ok := g.index[rel]; ok {
			v.live = true
			v.seeds = append(v.seeds, id)
			continue
		}
		if strings.HasPrefix(rel, "../") {
			continue
		}
		v.live = true
		if test, ok := snapshotOf(rel); ok {
			if v.direct[test] = true; !fileExists(filepath.Join(g.root, filepath.FromSlash(test))) {
				v.all, v.reason = true, "snapshot "+rel+" belongs to no file"
				return v
			}
			continue
		}
		if _, err := os.Lstat(filepath.Join(g.root, filepath.FromSlash(rel))); err != nil {
			v.reason = fmt.Sprintf("changed file %s is gone (deleted or renamed)", rel)
		} else {
			v.reason = fmt.Sprintf("changed file %s is not in the import graph", rel)
		}
		v.all = true
		return v
	}
	return v
}

func (g *Graph) globalReason(rel string) string {
	switch {
	case isLockfile(rel):
		return "lockfile or package manifest changed: " + rel
	case g.configs[rel]:
		return "tsconfig changed: " + rel
	case isToolConfig(rel):
		return "runner or tool config changed: " + rel
	case slices.Contains(g.s.global, rel):
		return "global input changed: " + rel
	case slices.Contains(strings.Split(rel, "/"), "__mocks__"):
		return "mock changed: " + rel
	}
	return ""
}

func (g *Graph) unreachedAppFile(seeds []int, tests []string) string {
	var ids []int
	for _, t := range tests {
		if id, ok := g.index[g.rel(t)]; ok {
			ids = append(ids, id)
		}
	}
	for _, seed := range seeds {
		if !g.s.inAppRoot(g.files[seed]) {
			continue
		}
		hit := g.closure([]int{seed}, g.rdeps)
		if !slices.ContainsFunc(ids, func(id int) bool { return hit[id] }) {
			return g.files[seed]
		}
	}
	return ""
}

func snapshotOf(rel string) (string, bool) {
	dir, name := path.Split(rel)
	test, ok := strings.CutSuffix(name, ".snap")
	if !ok || path.Base(dir) != "__snapshots__" {
		return "", false
	}
	return path.Join(path.Dir(path.Clean(dir)), test), true
}

// Affected returns the tests a change reaches, in the order of tests, from absolute or root-relative
// paths; all means every test must run, and reason names the first cause or summarises the selection.
func (g *Graph) Affected(changed, tests []string) (affected []string, all bool, reason string) {
	if g.s.broken != "" {
		return slices.Clone(tests), true, g.s.broken
	}
	v := g.classify(changed)
	if v.all {
		return slices.Clone(tests), true, v.reason
	}
	if !v.live {
		return nil, false, "no change reaches the import graph"
	}
	reached := g.closure(v.seeds, g.rdeps)
	if file := g.unreachedAppFile(v.seeds, tests); file != "" {
		return slices.Clone(tests), true, "app file " + file + " reaches no test through imports"
	}
	var globals []int
	for _, f := range g.s.global {
		if id, ok := g.index[f]; ok {
			globals = append(globals, id)
		}
	}
	for id, in := range g.closure(globals, g.deps) {
		switch {
		case in && reached[id]:
			return slices.Clone(tests), true, "a global input imports changed module " + g.files[id]
		case in && g.taint[id] != "":
			return slices.Clone(tests), true, "a global input reaches " + g.files[id] + ": " + g.taint[id]
		}
	}
	var tainted []int
	for id, t := range g.taint {
		if t != "" {
			tainted = append(tainted, id)
		}
	}
	unsafe := g.closure(tainted, g.rdeps)
	for _, t := range tests {
		rel := g.rel(t)
		id, ok := g.index[rel]
		if v.direct[rel] || !ok || !g.scanned[id] || reached[id] || unsafe[id] {
			affected = append(affected, t)
		}
	}
	return affected, false, fmt.Sprintf("%d of %d tests reach the change", len(affected), len(tests))
}

// Importers returns the tests that import one of the changed files, directly or through other modules, in the order of tests, and the
// tests whose imports the graph cannot follow; all means every test must run. Files the graph does not hold reach no test.
func (g *Graph) Importers(changed, tests []string) (affected []string, all bool, reason string) {
	if g.s.broken != "" {
		return slices.Clone(tests), true, g.s.broken
	}
	var seeds []int
	for _, c := range changed {
		if id, ok := g.index[g.rel(c)]; ok {
			seeds = append(seeds, id)
		}
	}
	reached := g.closure(seeds, g.rdeps)
	var globals []int
	for _, f := range g.s.global {
		if id, ok := g.index[f]; ok {
			globals = append(globals, id)
		}
	}
	for id, in := range g.closure(globals, g.deps) {
		if in && reached[id] {
			return slices.Clone(tests), true, "a global input imports changed module " + g.files[id]
		}
	}
	var tainted []int
	for id, t := range g.taint {
		if t != "" {
			tainted = append(tainted, id)
		}
	}
	unsafe := g.closure(tainted, g.rdeps)
	for _, t := range tests {
		id, ok := g.index[g.rel(t)]
		if !ok || !g.scanned[id] || reached[id] || unsafe[id] {
			affected = append(affected, t)
		}
	}
	return affected, false, fmt.Sprintf("%d of %d tests import a changed file or cannot be followed", len(affected), len(tests))
}
