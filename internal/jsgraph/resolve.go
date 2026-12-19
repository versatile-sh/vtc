package jsgraph

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	entryFile uint8 = 1 + iota
	entryDir
)

type resolution struct {
	files      []string
	pkg        string
	unresolved bool
}

type memoKey struct {
	dir, spec string
}

type resolver struct {
	root    string
	s       settings
	dirs    map[string]map[string]uint8
	links   map[string]bool
	reals   map[string]string
	pkgs    map[string]*jsonValue
	tsc     []*tsconfig
	configs map[string]bool
	memo    map[memoKey]resolution
}

func newResolver(root string, s settings) *resolver {
	return &resolver{
		root: root, s: s,
		dirs:    map[string]map[string]uint8{},
		links:   map[string]bool{},
		reals:   map[string]string{},
		pkgs:    map[string]*jsonValue{},
		configs: map[string]bool{},
		memo:    map[memoKey]resolution{},
	}
}

func (r *resolver) entries(dir string) map[string]uint8 {
	if e, ok := r.dirs[dir]; ok {
		return e
	}
	e := map[string]uint8{}
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		kind := d.Type()
		if kind&os.ModeSymlink != 0 {
			fi, err := os.Stat(filepath.Join(dir, d.Name()))
			if err != nil {
				continue
			}
			kind = fi.Mode().Type()
			r.links[filepath.Join(dir, d.Name())] = true
		}
		switch {
		case kind.IsDir():
			e[d.Name()] = entryDir
		case kind.IsRegular():
			e[d.Name()] = entryFile
		}
	}
	r.dirs[dir] = e
	return e
}

func (r *resolver) real(p string) string {
	if r.kind(p) != 0 && r.links[p] {
		if target, err := filepath.EvalSymlinks(p); err == nil {
			return target
		}
	}
	return filepath.Join(r.realDir(filepath.Dir(p)), filepath.Base(p))
}

func (r *resolver) realDir(dir string) string {
	real, ok := r.reals[dir]
	if !ok {
		var err error
		if real, err = filepath.EvalSymlinks(dir); err != nil {
			real = dir
		}
		r.reals[dir] = real
	}
	return real
}

func (r *resolver) kind(p string) uint8 {
	return r.entries(filepath.Dir(p))[filepath.Base(p)]
}

func (r *resolver) resolve(from string, rf ref) resolution {
	dir := filepath.Dir(from)
	if rf.Kind == kindTypes {
		return resolution{pkg: "types:" + rf.Spec}
	}
	if rf.Kind == kindReference {
		return r.found(r.file(filepath.Join(dir, filepath.FromSlash(rf.Spec))))
	}
	key := memoKey{dir, rf.Spec}
	if res, ok := r.memo[key]; ok {
		return res
	}
	res := r.mapped(dir, rf.Spec)
	r.memo[key] = res
	return res
}

func (r *resolver) found(files []string) resolution {
	if len(files) == 0 {
		return resolution{unresolved: true}
	}
	return resolution{files: files}
}

func (r *resolver) mapped(dir, spec string) resolution {
	for _, m := range r.s.mappers {
		names := m.names(spec)
		if names == nil {
			continue
		}
		for _, name := range names {
			if res := r.plain(dir, name); !res.unresolved {
				return res
			}
		}
		return resolution{unresolved: true}
	}
	return r.plain(dir, spec)
}

func (r *resolver) plain(dir, spec string) resolution {
	if spec == "" {
		return resolution{unresolved: true}
	}
	if builtin(spec) {
		return resolution{pkg: "node:" + strings.TrimPrefix(spec, "node:")}
	}
	native := filepath.FromSlash(spec)
	if filepath.IsAbs(native) {
		return r.located(r.file(native))
	}
	if spec == "." || spec == ".." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
		return r.located(r.file(filepath.Join(dir, native)))
	}
	if strings.HasPrefix(spec, "#") {
		return r.packageImports(dir, spec)
	}
	if files := r.tsPaths(dir, spec); len(files) > 0 {
		return r.located(files)
	}
	return r.bare(dir, spec)
}

func (r *resolver) located(files []string) resolution {
	if len(files) == 0 {
		return resolution{unresolved: true}
	}
	var res resolution
	for _, f := range files {
		if r.vendored(f) {
			res.pkg = "file:" + filepath.ToSlash(f)
		} else {
			res.files = append(res.files, f)
		}
	}
	return res
}

func (r *resolver) vendored(p string) bool {
	if rel, err := filepath.Rel(r.root, p); err == nil && r.inside(p) {
		p = rel
	}
	return slices.Contains(strings.Split(filepath.ToSlash(p), "/"), "node_modules")
}

func (r *resolver) file(p string) []string {
	if r.kind(p) == entryFile {
		return []string{p}
	}
	for _, ext := range r.s.exts {
		if r.kind(p+"."+ext) == entryFile {
			return []string{p + "." + ext}
		}
	}
	ext := filepath.Ext(p)
	for _, alt := range jsToTS[ext] {
		if q := strings.TrimSuffix(p, ext) + alt; r.kind(q) == entryFile {
			return []string{q}
		}
	}
	if r.kind(p) == entryDir {
		return r.dirEntry(p)
	}
	return nil
}

func (r *resolver) dirEntry(dir string) []string {
	var out []string
	if pkg := r.pkg(dir); pkg != nil {
		for _, field := range r.s.mains {
			if m := pkg.text(field); m != "" {
				if target := filepath.Join(dir, filepath.FromSlash(m)); target != dir {
					out = append(out, r.file(target)...)
				}
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, ext := range r.s.exts {
		if p := filepath.Join(dir, "index."+ext); r.kind(p) == entryFile {
			return []string{p}
		}
	}
	return nil
}

func (r *resolver) pkg(dir string) *jsonValue {
	if v, ok := r.pkgs[dir]; ok {
		return v
	}
	var v *jsonValue
	if r.kind(filepath.Join(dir, "package.json")) == entryFile {
		if data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, "package.json"))); err == nil {
			v, _ = parseJSON(data)
		}
	}
	r.pkgs[dir] = v
	return v
}

func (r *resolver) packageImports(dir, spec string) resolution {
	for d := dir; ; d = filepath.Dir(d) {
		if pkg := r.pkg(d); pkg != nil {
			var files []string
			leaf := ""
			for _, t := range targets(pkg.get("imports"), spec, r.s.conds) {
				if strings.HasPrefix(t, "./") {
					files = append(files, r.file(filepath.Join(d, filepath.FromSlash(t)))...)
				} else if res := r.plain(d, t); !res.unresolved {
					files = append(files, res.files...)
					leaf = res.pkg
				}
			}
			if len(files) == 0 && leaf != "" {
				return resolution{pkg: leaf}
			}
			return r.located(files)
		}
		if filepath.Dir(d) == d {
			return resolution{unresolved: true}
		}
	}
}

func (r *resolver) bare(dir, spec string) resolution {
	name, sub := splitPackage(spec)
	for d := dir; ; d = filepath.Dir(d) {
		for _, md := range r.s.modDirs {
			base := filepath.Join(d, md)
			if r.kind(base) != entryDir {
				continue
			}
			if res, ok := r.inModuleDir(base, md, name, sub, spec); ok {
				return res
			}
		}
		if filepath.Dir(d) == d {
			return resolution{unresolved: true}
		}
	}
}

func (r *resolver) inModuleDir(base, md, name, sub, spec string) (resolution, bool) {
	cand := filepath.Join(base, filepath.FromSlash(name))
	if md != "node_modules" {
		files := r.file(filepath.Join(base, filepath.FromSlash(spec)))
		return r.located(files), len(files) > 0
	}
	switch r.kind(cand) {
	case entryDir:
	case entryFile:
		return resolution{pkg: "pkg:" + name}, true
	default:
		if len(r.file(cand)) > 0 {
			return resolution{pkg: "pkg:" + name}, true
		}
		return resolution{}, false
	}
	real, err := filepath.EvalSymlinks(cand)
	if err != nil || r.vendored(real) {
		return resolution{pkg: "pkg:" + name, files: r.rootMocks(spec)}, true
	}
	return r.located(r.localPackage(real, sub)), true
}

func (r *resolver) inside(p string) bool {
	rel, err := filepath.Rel(r.root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (r *resolver) rootMocks(spec string) []string {
	var out []string
	for _, root := range r.s.roots {
		base := filepath.Join(r.root, filepath.FromSlash(root), "__mocks__", filepath.FromSlash(spec))
		out = append(out, r.file(base)...)
	}
	return out
}

func (r *resolver) localPackage(dir, sub string) []string {
	pkg := r.pkg(dir)
	if exp := pkg.get("exports"); exp != nil {
		var out []string
		for _, t := range targets(exportsMap(exp), sub, r.s.conds) {
			out = append(out, r.file(filepath.Join(dir, filepath.FromSlash(t)))...)
		}
		return out
	}
	if sub == "." {
		return r.dirEntry(dir)
	}
	return r.file(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(sub, "./"))))
}

func splitPackage(spec string) (string, string) {
	parts := strings.SplitN(spec, "/", 3)
	n := 1
	if strings.HasPrefix(spec, "@") && len(parts) > 1 {
		n = 2
	}
	if len(parts) <= n {
		return spec, "."
	}
	name := strings.Join(parts[:n], "/")
	return name, "." + spec[len(name):]
}

func exportsMap(exp *jsonValue) *jsonValue {
	if exp.kind == jsonObject && len(exp.keys) > 0 && strings.HasPrefix(exp.keys[0], ".") {
		return exp
	}
	return &jsonValue{kind: jsonObject, keys: []string{"."}, vals: []*jsonValue{exp}}
}

func targets(m *jsonValue, sub string, conds []string) []string {
	if m == nil || m.kind != jsonObject {
		return nil
	}
	if v := m.get(sub); v != nil {
		return conditional(v, "", conds)
	}
	best, bestKey := -1, ""
	for i, k := range m.keys {
		prefix, suffix, ok := strings.Cut(k, "*")
		if ok && strings.HasPrefix(sub, prefix) && strings.HasSuffix(sub, suffix) && len(sub) >= len(prefix)+len(suffix) && len(prefix) > len(bestKey) {
			best, bestKey = i, prefix
		}
	}
	if best >= 0 {
		k := m.keys[best]
		prefix, suffix, _ := strings.Cut(k, "*")
		return conditional(m.vals[best], sub[len(prefix):len(sub)-len(suffix)], conds)
	}
	for i, k := range m.keys {
		if strings.HasSuffix(k, "/") && strings.HasPrefix(sub, k) {
			var out []string
			for _, t := range conditional(m.vals[i], "", conds) {
				out = append(out, t+sub[len(k):])
			}
			return out
		}
	}
	return nil
}

func conditional(v *jsonValue, star string, conds []string) []string {
	switch v.kind {
	case jsonString:
		return []string{strings.ReplaceAll(v.str, "*", star)}
	case jsonArray:
		var out []string
		for _, e := range v.vals {
			out = append(out, conditional(e, star, conds)...)
		}
		return out
	case jsonObject:
		var out []string
		for i, k := range v.keys {
			if k == "default" || conds == nil || slices.Contains(conds, k) {
				out = append(out, conditional(v.vals[i], star, conds)...)
			}
		}
		return out
	}
	return nil
}

var builtins = map[string]bool{
	"assert": true, "async_hooks": true, "buffer": true, "child_process": true, "cluster": true,
	"console": true, "constants": true, "crypto": true, "dgram": true, "diagnostics_channel": true,
	"dns": true, "domain": true, "events": true, "fs": true, "http": true, "http2": true, "https": true,
	"inspector": true, "module": true, "net": true, "os": true, "path": true, "perf_hooks": true,
	"process": true, "punycode": true, "querystring": true, "readline": true, "repl": true,
	"stream": true, "string_decoder": true, "sys": true, "timers": true, "tls": true,
	"trace_events": true, "tty": true, "url": true, "util": true, "v8": true, "vm": true,
	"wasi": true, "worker_threads": true, "zlib": true,
}

func builtin(spec string) bool {
	if strings.HasPrefix(spec, "node:") {
		return true
	}
	name, _, _ := strings.Cut(spec, "/")
	return builtins[name]
}
