package playwright

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/jsgraph"
)

// Skip is a changed file the selection leaves out, with the proof that no end-to-end run depends on it.
type Skip struct {
	File   string
	Reason string
}

type serverInfo struct {
	known    bool
	cwds     []string
	commands []string
}

func serverOf(raw json.RawMessage, configDir string) serverInfo {
	type one struct {
		Command string `json:"command"`
		Cwd     string `json:"cwd"`
	}
	var list []one
	var single one
	switch {
	case json.Unmarshal(raw, &list) == nil && len(list) > 0:
	case json.Unmarshal(raw, &single) == nil && single.Command != "":
		list = []one{single}
	default:
		return serverInfo{}
	}
	out := serverInfo{known: true}
	for _, s := range list {
		if s.Command == "" {
			return serverInfo{}
		}
		cwd := s.Cwd
		switch {
		case cwd == "":
			cwd = configDir
		case !filepath.IsAbs(cwd):
			cwd = filepath.Join(configDir, cwd)
		}
		out.cwds = append(out.cwds, cwd)
		out.commands = append(out.commands, s.Command)
	}
	return out
}

var testName = regexp.MustCompile(`\.(test|spec)\.[cm]?[jt]sx?$`)

func isTestPath(rel string) bool {
	return testName.MatchString(rel) || slices.Contains(strings.Split(rel, "/"), "__tests__")
}

var (
	buildNames    = []string{"package.json", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "pnpm-workspace.yaml", "bun.lock", "bun.lockb", ".npmrc", ".nvmrc", ".node-version", ".browserslistrc", ".swcrc"}
	buildPrefixes = []string{"tsconfig", "jsconfig", ".babelrc", ".env", "Dockerfile"}
)

func buildInput(rel string) bool {
	base := path.Base(rel)
	return slices.Contains(buildNames, base) || strings.Contains(base, ".config.") ||
		slices.ContainsFunc(buildPrefixes, func(p string) bool { return strings.HasPrefix(base, p) })
}

type manifest struct {
	Name string
	Raw  string
	Deps []string
}

const maxManifestDirs = 100_000

func readManifests(root string) (map[string]manifest, bool) {
	top, err := os.OpenRoot(root)
	if err != nil {
		return nil, false
	}
	defer func() { _ = top.Close() }()
	fsys := top.FS()
	out := map[string]manifest{}
	seen := 0
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if seen++; seen > maxManifestDirs {
				return fs.ErrInvalid
			}
			if p != "." && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() != "package.json" || !d.Type().IsRegular() {
			return nil
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		var doc struct {
			Name string            `json:"name"`
			A    map[string]string `json:"dependencies"`
			B    map[string]string `json:"devDependencies"`
			C    map[string]string `json:"peerDependencies"`
			D    map[string]string `json:"optionalDependencies"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			return fs.ErrInvalid
		}
		m := manifest{Name: doc.Name, Raw: string(raw)}
		for _, deps := range []map[string]string{doc.A, doc.B, doc.C, doc.D} {
			for name := range deps {
				m.Deps = append(m.Deps, name)
			}
		}
		out[path.Dir(p)] = m
		return nil
	})
	return out, err == nil
}

type judge struct {
	root    string
	cov     *Coverage
	server  serverInfo
	graph   func() (*jsgraph.Graph, error)
	runtime []string
	loaded  []string
	dir     string
	specs   []string
}

func newJudge(cov *Coverage, r reachConfig, graph func() (*jsgraph.Graph, error), dir string, specs []string) *judge {
	j := &judge{root: cov.Root, cov: cov, server: r.server, graph: graph, dir: dir, specs: specs}
	seen := map[string]bool{}
	for _, ids := range cov.Map.Specs {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				j.loaded = append(j.loaded, id)
				j.runtime = append(j.runtime, filepath.Join(cov.Root, filepath.FromSlash(id)))
			}
		}
	}
	return j
}

func (j *judge) why(rel string) string {
	if why := j.unitTest(rel); why != "" {
		return why
	}
	return j.outsideApp(rel)
}

func (j *judge) unitTest(rel string) string {
	if !isTestPath(rel) || !slices.Contains(scriptExts, strings.ToLower(path.Ext(rel))) {
		return ""
	}
	g, err := j.graph()
	if err != nil {
		return ""
	}
	importers, known := g.ImportedBy(filepath.Join(j.root, filepath.FromSlash(rel)), j.runtime)
	if !known || slices.ContainsFunc(importers, func(f string) bool { return !isTestPath(f) || j.isSpec(f) }) {
		return ""
	}
	return "a test of another runner outside the end-to-end test directories, imported by no module that is not a test"
}

func (j *judge) isSpec(importer string) bool {
	rel, err := filepath.Rel(j.root, filepath.Join(j.dir, filepath.FromSlash(importer)))
	return err != nil || slices.Contains(j.specs, filepath.ToSlash(rel))
}

func (j *judge) outsideApp(rel string) string {
	if !j.server.known || buildInput(rel) {
		return ""
	}
	ms, ok := readManifests(j.root)
	if !ok {
		return ""
	}
	pkg := ""
	for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
		if _, has := ms[d]; has {
			pkg = d
			break
		}
	}
	if pkg == "" {
		return ""
	}
	byName := map[string]string{}
	for dir, m := range ms {
		if m.Name != "" {
			byName[m.Name] = dir
		}
	}
	reached := j.appPackages(ms)
	for _, d := range reached {
		if d != "." && (inside(d, pkg) || inside(pkg, d)) {
			return ""
		}
	}
	queue := slices.Clone(reached)
	seen := map[string]bool{}
	for len(queue) > 0 {
		d := queue[0]
		queue = queue[1:]
		if seen[d] {
			continue
		}
		seen[d] = true
		for _, dep := range ms[d].Deps {
			if dir, ok := byName[dep]; ok {
				if dir == pkg {
					return ""
				}
				queue = append(queue, dir)
			}
		}
	}
	name := ms[pkg].Name
	texts := slices.Clone(j.server.commands)
	for _, d := range reached {
		texts = append(texts, ms[d].Raw)
	}
	if slices.ContainsFunc(texts, func(t string) bool {
		return strings.Contains(t, pkg+"/") || strings.Contains(t, `"`+pkg+`"`) || (name != "" && strings.Contains(t, name))
	}) {
		return ""
	}
	g, err := j.graph()
	if err != nil || g.Names([]string{pkg}) {
		return ""
	}
	return fmt.Sprintf("it lies in package %s, which the web server's application (%s) does not load, depend on or name", pkg, strings.Join(relDirs(j.root, j.server.cwds), ", "))
}

func (j *judge) appPackages(ms map[string]manifest) []string {
	near := func(rel string) string {
		for d := rel; ; d = path.Dir(d) {
			if _, ok := ms[d]; ok || d == "." || d == "/" {
				return d
			}
		}
	}
	set := map[string]bool{".": true}
	for _, cwd := range relDirs(j.root, j.server.cwds) {
		set[near(cwd)] = true
	}
	for _, id := range j.loaded {
		set[near(path.Dir(id))] = true
	}
	out := make([]string, 0, len(set))
	for d := range set {
		if _, ok := ms[d]; ok {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out
}

func relDirs(root string, abs []string) []string {
	out := make([]string, 0, len(abs))
	for _, d := range abs {
		if r, err := filepath.Rel(root, d); err == nil && !strings.HasPrefix(r, "..") {
			out = append(out, filepath.ToSlash(r))
		} else {
			out = append(out, ".")
		}
	}
	return out
}

func (j *judge) leaveOut(app []string, specs []string) (rest []string, skipped []Skip) {
	for _, f := range app {
		rel, ok := j.cov.rel(f)
		if !ok || len(j.cov.Map.Exercised([]string{rel}, specs)) > 0 {
			rest = append(rest, f)
			continue
		}
		if _, err := os.Lstat(f); err != nil {
			rest = append(rest, f)
			continue
		}
		if why := j.why(rel); why != "" {
			skipped = append(skipped, Skip{File: rel, Reason: why})
			continue
		}
		rest = append(rest, f)
	}
	return rest, skipped
}
