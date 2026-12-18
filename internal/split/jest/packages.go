package jest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const packagesSchema = 2

var (
	packageReads = regexp.MustCompile("[\"'`](?:node:)?(?:fs|fs/promises|child_process|worker_threads)[\"'`]" +
		"|(?:\\brequire\\w*\\(\\s*|\\bfrom\\s*|\\bimport\\s*\\(?\\s*)[\"'`](?:node:)?(?:module|vm|cluster|inspector)[\"'`]" +
		"|\\b(?:getBuiltinModule|_linkedBinding|dlopen)\\b|\\bprocess\\.binding\\(\\s*(?:[\"'`](?:fs|spawn_sync|process_wrap|natives|contextify)|[^\"'`\\s])")
	loaders       = []string{"proxyquire", "rewire", "import-fresh", "mock-require", "require-all", "esmock", "jiti", "tsx", "ts-node"}
	runnerPackage = []string{
		"jest", "jest-circus", "jest-environment-jsdom", "jest-environment-node", "jest-jasmine2", "jest-runner", "jest-config", "babel-jest", "ts-jest", "@swc/jest", "expect", "@testing-library/dom",
	}
)

type packageFacts struct {
	Stamp string   `json:"stamp"`
	Reads bool     `json:"reads"`
	Ends  bool     `json:"ends"`
	Needs []string `json:"needs"`
}

// Packages tells which installed packages may read files, start processes or depend on more than files, by the text of the package and
// of every package it depends on. What it learns of a package is kept under the cache folder.
type Packages struct {
	path  string
	known map[string]packageFacts
	next  map[string]packageFacts
	seen  map[string]string
}

// OpenPackages reads what is kept of the packages of the project at root in the folder dir; an empty dir keeps nothing.
func OpenPackages(root, dir string) *Packages {
	p := &Packages{next: map[string]packageFacts{}, seen: map[string]string{}}
	if dir == "" {
		return p
	}
	sum := sha256.Sum256([]byte(root))
	p.path = filepath.Join(dir, "jspackages", hex.EncodeToString(sum[:12])+".json")
	var kept struct {
		Schema   int                     `json:"schema"`
		Packages map[string]packageFacts `json:"packages"`
	}
	if raw, err := os.ReadFile(p.path); err == nil && json.Unmarshal(raw, &kept) == nil && kept.Schema == packagesSchema {
		p.known = kept.Packages
	}
	return p
}

// Save keeps what was learned for the next run.
func (p *Packages) Save() error {
	if p.path == "" || len(p.next) == 0 {
		return nil
	}
	all := maps.Clone(p.known)
	if all == nil {
		all = map[string]packageFacts{}
	}
	maps.Copy(all, p.next)
	raw, err := json.Marshal(map[string]any{"schema": packagesSchema, "packages": all})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d", p.path, os.Getpid())
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.path)
}

// Reader names the package that may read files on its own when a module in the folder from imports the package name: that package or one
// it depends on, or "" when none does. A package that is not installed counts as one that reads.
func (p *Packages) Reader(from, name string) string {
	return p.find(from, name, "reads", runnerOwn, func(f packageFacts) bool { return f.Reads })
}

// Opener is as Reader for a package that may also ask a server, the clock or chance.
func (p *Packages) Opener(from, name string) string {
	return p.find(from, name, "opens", runnerOwn, func(f packageFacts) bool { return f.Reads || f.Ends })
}

// Tool names a transformer or a Babel plugin of the project at root, or a package it depends on, that may read files on its own; the
// packages of Babel itself do not count. configs are the project's shared files.
func (p *Packages) Tool(root string, project Project, configs []string) string {
	for _, name := range project.tools(root, configs) {
		if by := p.PluginReader(root, name); by != "" {
			return by
		}
	}
	return ""
}

// PluginReader is as Reader for what a Babel config loads: the packages of Babel itself do not count.
func (p *Packages) PluginReader(from, name string) string {
	return p.find(from, name, "tool", func(n string) bool { return runnerOwn(n) || strings.HasPrefix(n, "@babel/") }, func(f packageFacts) bool { return f.Reads })
}

// PackageOf is the installed package an import outside the project goes to, as the import graph names it: pkg:<name>, or file:<path> for
// a file in node_modules; "" for anything else.
func PackageOf(outside string) string {
	if name, ok := strings.CutPrefix(outside, "pkg:"); ok {
		return name
	}
	if file, ok := strings.CutPrefix(outside, "file:"); ok {
		if names := packagesOf(file); len(names) > 0 {
			return names[0]
		}
	}
	return ""
}

func runnerOwn(name string) bool {
	return slices.Contains(runnerPackage, name) || strings.HasPrefix(name, "@jest/") || strings.HasPrefix(name, "@types/")
}

func (p *Packages) find(from, name, question string, own func(string) bool, is func(packageFacts) bool) string {
	if own(name) {
		return ""
	}
	dir, ok := installedIn(from, name)
	if !ok {
		return name
	}
	key := question + " " + dir
	if _, ok := p.seen[key]; !ok {
		p.seen[key] = p.search(dir, name, own, is)
	}
	return p.seen[key]
}

func (p *Packages) search(dir, name string, own func(string) bool, is func(packageFacts) bool) string {
	type at struct{ dir, name string }
	met, queue := map[string]bool{dir: true}, []at{{dir, name}}
	for len(queue) > 0 {
		q := queue[0]
		queue = queue[1:]
		if !vendored(filepath.ToSlash(q.dir)) {
			continue
		}
		facts, err := p.facts(q.dir)
		if err != nil || is(facts) || slices.Contains(loaders, q.name) {
			return q.name
		}
		for _, need := range facts.Needs {
			if d, ok := installedIn(q.dir, need); ok && !met[d] && !own(need) {
				met[d] = true
				queue = append(queue, at{d, need})
			}
		}
	}
	return ""
}

func (p *Packages) facts(dir string) (packageFacts, error) {
	manifest := filepath.Join(dir, "package.json")
	info, err := os.Stat(manifest)
	if err != nil {
		return packageFacts{}, err
	}
	stamp := fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
	if f, ok := p.known[dir]; ok && f.Stamp == stamp {
		return f, nil
	}
	raw, err := os.ReadFile(filepath.Clean(manifest))
	if err != nil {
		return packageFacts{}, err
	}
	var needs struct {
		Dependencies map[string]any `json:"dependencies"`
		Optional     map[string]any `json:"optionalDependencies"`
		Peer         map[string]any `json:"peerDependencies"`
	}
	if err := json.Unmarshal(raw, &needs); err != nil {
		return packageFacts{}, err
	}
	f := packageFacts{Stamp: stamp}
	all := map[string]any{}
	for _, m := range []map[string]any{needs.Dependencies, needs.Optional, needs.Peer} {
		maps.Copy(all, m)
	}
	f.Needs = slices.Sorted(maps.Keys(all))
	if f.Reads, f.Ends, err = textOf(dir); err != nil {
		return packageFacts{}, err
	}
	p.next[dir] = f
	return f, nil
}

func textOf(dir string) (reads, ends bool, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, false, err
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(f string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "node_modules":
			return fs.SkipDir
		case d.IsDir() || !d.Type().IsRegular():
			return nil
		case path.Ext(f) == ".node":
			reads = true
			return fs.SkipAll
		case !source(f) || strings.Contains(path.Base(f), ".d."):
			return nil
		}
		raw, err := root.ReadFile(f)
		if err != nil {
			return err
		}
		ends = ends || openEnds.Match(raw)
		if packageReads.Match(raw) {
			reads = true
			return fs.SkipAll
		}
		return nil
	})
	return reads, ends, err
}

func installedIn(from, name string) (string, bool) {
	for d := from; ; d = filepath.Dir(d) {
		base := filepath.Join(d, "node_modules")
		if filepath.Base(d) == "node_modules" {
			base = d
		}
		if real, err := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(name))); err == nil {
			return real, true
		}
		if filepath.Dir(d) == d {
			return "", false
		}
	}
}

// SetupPackages are the installed packages the config runs beside the tests: setup files, environments, snapshot serializers and all
// else it names, but the transform, which Tool covers, the mapped modules and prettier.
func (p Project) SetupPackages() []string {
	var decoded map[string]any
	if json.Unmarshal(p.raw, &decoded) != nil {
		return nil
	}
	for _, key := range []string{"transform", "moduleNameMapper", "prettierPath", "cacheDirectory"} {
		delete(decoded, key)
	}
	var out []string
	walkStrings(decoded, func(s string) {
		if !filepath.IsAbs(s) {
			return
		}
		if info, err := os.Stat(s); err == nil && info.Mode().IsRegular() {
			out = append(out, packagesOf(s)...)
		}
	})
	slices.Sort(out)
	return slices.Compact(out)
}

var (
	quotedName = regexp.MustCompile("(\\brequire\\(\\s*|\\bfrom\\s*|\\bimport\\s*\\(?\\s*)?[\"'`](module:)?((?:@[\\w.-]+/)?[\\w-][\\w.-]*|@[\\w.-]+)(?:/[\\w./-]*)?[\"'`]")
	babelFile  = regexp.MustCompile(`^(?:babel\.config|\.babelrc)(?:\.|$)`)
	babelNamed = regexp.MustCompile(`^(?:@[\w.-]+/)?babel-(?:plugin|preset)(?:-|$)`)
)

func (p Project) tools(root string, configs []string) []string {
	out := packagesOf(string(p.Transform))
	texts := pluginsOf(p.Transform)
	for _, f := range configs {
		base := path.Base(f)
		if !babelFile.MatchString(base) && base != "package.json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Clean(filepath.Join(root, filepath.FromSlash(f))))
		if err == nil && (base != "package.json" || strings.Contains(string(raw), `"babel"`)) {
			texts = append(texts, string(raw))
		}
	}
	for _, text := range texts {
		for _, m := range quotedName.FindAllStringSubmatch(text, -1) {
			names := []string{m[3]}
			if m[1] == "" && m[2] == "" && !babelNamed.MatchString(m[3]) {
				names = babelNames(m[3])
			}
			out = append(out, slices.DeleteFunc(names, func(n string) bool { _, ok := installedIn(root, n); return !ok })...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func babelNames(name string) []string {
	scope, rest, scoped := strings.Cut(name, "/")
	switch {
	case scoped:
		return []string{name, scope + "/babel-plugin-" + rest, scope + "/babel-preset-" + rest}
	case strings.HasPrefix(name, "@"):
		return []string{name + "/babel-plugin", name + "/babel-preset"}
	}
	return []string{"babel-plugin-" + name, "babel-preset-" + name}
}

func pluginsOf(transform json.RawMessage) []string {
	var decoded any
	if json.Unmarshal(transform, &decoded) != nil {
		return nil
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for key, e := range x {
				if key == "plugins" || key == "presets" {
					raw, _ := json.Marshal(e)
					out = append(out, string(raw))
				}
				walk(e)
			}
		}
	}
	walk(decoded)
	return out
}

var modulePath = regexp.MustCompile(`node_modules/((?:@[\w.-]+/)?[\w.-]+)(?:/[\w.@-]+)*`)

func packagesOf(text string) []string {
	var out []string
	for _, m := range modulePath.FindAllString(filepath.ToSlash(text), -1) {
		last := m[strings.LastIndex(m, "node_modules/")+len("node_modules/"):]
		parts := strings.SplitN(last, "/", 3)
		n := 1
		if strings.HasPrefix(last, "@") && len(parts) > 1 {
			n = 2
		}
		out = append(out, strings.Join(parts[:n], "/"))
	}
	return out
}
