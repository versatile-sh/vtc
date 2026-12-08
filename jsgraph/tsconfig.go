package jsgraph

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type pathRule struct {
	prefix, suffix string
	star           bool
	targets        []string
}

type tsconfig struct {
	dir     string
	baseURL string
	rules   []pathRule
}

type tsLayer struct {
	baseURL  string
	pathsDir string
	paths    *jsonValue
}

func (r *resolver) loadTSConfigs(files []string) error {
	for _, f := range files {
		layer, err := r.tsLayer(f, 0)
		if err != nil {
			return err
		}
		tc := &tsconfig{dir: filepath.Dir(f), baseURL: layer.baseURL}
		base := layer.pathsDir
		if layer.baseURL != "" {
			base = layer.baseURL
		}
		tc.rules = pathRules(layer.paths, base)
		r.tsc = append(r.tsc, tc)
	}
	slices.SortStableFunc(r.tsc, func(a, b *tsconfig) int { return len(b.dir) - len(a.dir) })
	return nil
}

func (r *resolver) tsLayer(file string, depth int) (tsLayer, error) {
	if depth > 16 {
		return tsLayer{}, fmt.Errorf("jsgraph: %s: extends chain is too deep", file)
	}
	if r.inside(file) && !r.vendored(file) {
		if rel, err := filepath.Rel(r.root, file); err == nil {
			r.configs[filepath.ToSlash(rel)] = true
		}
	}
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return tsLayer{}, fmt.Errorf("jsgraph: read %s: %w", file, err)
	}
	doc, err := parseJSON(stripJSONC(data))
	if err != nil {
		return tsLayer{}, fmt.Errorf("jsgraph: parse %s: %w", file, err)
	}
	var layer tsLayer
	for _, ext := range extendsList(doc.get("extends")) {
		parent := r.extendsFile(filepath.Dir(file), ext)
		if parent == "" {
			return tsLayer{}, fmt.Errorf("jsgraph: %s: cannot find extended config %q", file, ext)
		}
		up, err := r.tsLayer(parent, depth+1)
		if err != nil {
			return tsLayer{}, err
		}
		layer.baseURL = cmpOr(up.baseURL, layer.baseURL)
		if up.paths != nil {
			layer.paths, layer.pathsDir = up.paths, up.pathsDir
		}
	}
	opts := doc.get("compilerOptions")
	if b := opts.text("baseUrl"); b != "" {
		layer.baseURL = filepath.Join(filepath.Dir(file), filepath.FromSlash(b))
	}
	if p := opts.get("paths"); p != nil && p.kind == jsonObject {
		layer.paths, layer.pathsDir = p, filepath.Dir(file)
	}
	return layer, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func extendsList(v *jsonValue) []string {
	if v == nil {
		return nil
	}
	if v.kind == jsonString {
		return []string{v.str}
	}
	var out []string
	for _, e := range v.vals {
		if e.kind == jsonString {
			out = append(out, e.str)
		}
	}
	return out
}

func (r *resolver) extendsFile(dir, ext string) string {
	native := filepath.FromSlash(ext)
	var cands []string
	if filepath.IsAbs(native) || strings.HasPrefix(ext, ".") {
		p := native
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, native)
		}
		cands = []string{p, p + ".json"}
	} else {
		for d := dir; ; d = filepath.Dir(d) {
			p := filepath.Join(d, "node_modules", native)
			cands = append(cands, p, p+".json", filepath.Join(p, "tsconfig.json"))
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	for _, c := range cands {
		if r.kind(c) == entryFile {
			return c
		}
	}
	return ""
}

func pathRules(paths *jsonValue, base string) []pathRule {
	if paths == nil {
		return nil
	}
	var rules []pathRule
	for i, k := range paths.keys {
		prefix, suffix, star := strings.Cut(k, "*")
		rule := pathRule{prefix: prefix, suffix: suffix, star: star}
		for _, t := range paths.vals[i].vals {
			if t.kind == jsonString {
				rule.targets = append(rule.targets, filepath.Join(base, filepath.FromSlash(t.str)))
			}
		}
		rules = append(rules, rule)
	}
	slices.SortStableFunc(rules, func(a, b pathRule) int {
		if a.star != b.star {
			if a.star {
				return 1
			}
			return -1
		}
		return len(b.prefix) - len(a.prefix)
	})
	return rules
}

func (r *resolver) tsPaths(dir, spec string) []string {
	tc := r.configFor(dir)
	if tc == nil {
		return nil
	}
	for _, rule := range tc.rules {
		star, ok := rule.match(spec)
		if !ok {
			continue
		}
		for _, t := range rule.targets {
			if files := r.file(strings.Replace(t, "*", star, 1)); len(files) > 0 {
				return files
			}
		}
	}
	if tc.baseURL != "" {
		return r.file(filepath.Join(tc.baseURL, filepath.FromSlash(spec)))
	}
	return nil
}

func (rule pathRule) match(spec string) (string, bool) {
	if !rule.star {
		return "", spec == rule.prefix
	}
	if len(spec) < len(rule.prefix)+len(rule.suffix) || !strings.HasPrefix(spec, rule.prefix) || !strings.HasSuffix(spec, rule.suffix) {
		return "", false
	}
	return spec[len(rule.prefix) : len(spec)-len(rule.suffix)], true
}

func (r *resolver) configFor(dir string) *tsconfig {
	for _, tc := range r.tsc {
		if rel, err := filepath.Rel(tc.dir, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return tc
		}
	}
	return nil
}
