package playwright

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/jsgraph"
	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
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
	Name    string
	Raw     string
	Rest    string
	Scripts map[string]string
	Deps    []string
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
			Name    string            `json:"name"`
			Scripts map[string]string `json:"scripts"`
			A       map[string]string `json:"dependencies"`
			B       map[string]string `json:"devDependencies"`
			C       map[string]string `json:"peerDependencies"`
			D       map[string]string `json:"optionalDependencies"`
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(raw, &fields) != nil {
			return fs.ErrInvalid
		}
		delete(fields, "scripts")
		rest, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		m := manifest{Name: doc.Name, Raw: string(raw), Rest: string(rest), Scripts: doc.Scripts}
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
	root     string
	cov      *Coverage
	server   serverInfo
	graph    func() (*jsgraph.Graph, error)
	runtime  []string
	loaded   []string
	dir      string
	specs    []string
	testDirs []string
	entries  []string

	manifests   map[string]manifest
	manifestsOK bool
	manifestsOf bool
	serving     serverRuntime
	servingOK   bool
	servingOf   bool
	texts       map[string]string
	refused     []string
	testText    string
	testTextOK  bool
}

type serverRuntime struct {
	scripts      []string
	exact        bool
	files        []string
	opaque       bool
	served       []string
	servedOpaque bool
}

func newJudge(cov *Coverage, r reachConfig, graph func() (*jsgraph.Graph, error), dir string, specs []string) *judge {
	j := &judge{root: cov.Root, cov: cov, server: r.server, graph: graph, dir: dir, specs: specs, texts: map[string]string{}}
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
	for _, d := range r.testDirs {
		if rel, ok := cov.rel(d); ok {
			j.testDirs = append(j.testDirs, rel)
		}
	}
	for _, f := range append([]string{r.config}, r.setup...) {
		if f != "" {
			j.entries = append(j.entries, f)
		}
	}
	return j
}

func (j *judge) notes() string {
	if j == nil || len(j.refused) == 0 {
		return ""
	}
	return " (not left out: " + strings.Join(j.refused, "; ") + ")"
}

func (j *judge) keep(rel, why string) string {
	j.refused = append(j.refused, rel+": "+why)
	return ""
}

func (j *judge) why(rel string) string {
	if why := j.unitTest(rel); why != "" {
		return why
	}
	if why := j.document(rel); why != "" {
		return why
	}
	if buildInput(rel) && !j.unusedBuildInput(rel) {
		return j.keep(rel, "a build input")
	}
	return j.outsideApp(rel)
}

func (j *judge) unitTest(rel string) string {
	if !isTestPath(rel) || !slices.Contains(scriptExts, strings.ToLower(path.Ext(rel))) {
		return ""
	}
	g, err := j.graph()
	if err != nil {
		return j.keep(rel, "the import graph could not be built")
	}
	abs := filepath.Join(j.root, filepath.FromSlash(rel))
	if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
		if g.Names([]string{strings.TrimSuffix(rel, path.Ext(rel))}) {
			return j.keep(rel, "a deleted test file that a module names")
		}
		return "a test of another runner that is gone and that no module names"
	}
	importers, known := g.ImportedBy(abs, j.runtime)
	if !known {
		return j.keep(rel, "a test file the import graph cannot vouch for, or a module the application loaded computes an import")
	}
	if i := slices.IndexFunc(importers, func(f string) bool { return !isTestPath(f) || j.isSpec(f) }); i >= 0 {
		return j.keep(rel, "a test file imported by "+importers[i])
	}
	return "a test of another runner outside the end-to-end test directories, imported by no module that is not a test"
}

func (j *judge) leaveOutTests(files, specs, specRels []string) (rest []string, skipped []Skip) {
	for _, f := range files {
		rel, ok := j.cov.rel(f)
		if !ok || slices.Contains(specs, f) || !isTestPath(rel) || len(j.cov.Map.Exercised([]string{rel}, specRels)) > 0 {
			rest = append(rest, f)
			continue
		}
		before := len(j.refused)
		if why := j.unitTest(rel); why != "" {
			skipped = append(skipped, Skip{File: rel, Reason: why})
			continue
		}
		j.refused = j.refused[:before]
		rest = append(rest, f)
	}
	return rest, skipped
}

func (j *judge) isSpec(importer string) bool {
	rel, err := filepath.Rel(j.root, filepath.Join(j.dir, filepath.FromSlash(importer)))
	return err != nil || slices.Contains(j.specs, filepath.ToSlash(rel))
}

var docExts = []string{".md", ".mdx", ".markdown", ".txt", ".rst", ".adoc"}

func isDoc(rel string) bool {
	return slices.Contains(docExts, strings.ToLower(path.Ext(rel))) || slices.Contains(inertNames, path.Base(rel)) || isTypeDeclaration(rel)
}

func isTypeDeclaration(rel string) bool {
	base := path.Base(rel)
	for _, suffix := range []string{".flow", ".d.ts", ".d.mts", ".d.cts"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func (j *judge) document(rel string) string {
	if !isDoc(rel) || buildInput(rel) || slices.ContainsFunc(j.testDirs, func(d string) bool { return inside(d, rel) }) {
		return ""
	}
	needles := []string{rel, path.Base(rel)}
	if dir := path.Dir(rel); dir != "." {
		needles = append(needles, dir)
	}
	if j.named(needles) {
		return j.keep(rel, "a document that a script or a module an end-to-end run uses names, or the usage cannot be read")
	}
	return "it is documentation that no script of the web server and no module an end-to-end run loads names"
}

func (j *judge) manifestSet() (map[string]manifest, bool) {
	if !j.manifestsOf {
		j.manifestsOf = true
		j.manifests, j.manifestsOK = readManifests(j.root)
	}
	return j.manifests, j.manifestsOK
}

func (j *judge) runtimeOf() (serverRuntime, bool) {
	if j.servingOf {
		return j.serving, j.servingOK
	}
	j.servingOf = true
	ms, ok := j.manifestSet()
	if !ok || !j.server.known {
		return serverRuntime{}, false
	}
	var entries []scriptEntry
	for i, cwd := range relDirs(j.root, j.server.cwds) {
		entries = append(entries, scriptEntry{dir: cwd, command: j.server.commands[i]})
	}
	texts, args, exact := reachableScripts(ms, entries)
	if !exact {
		for _, d := range j.appPackages(ms) {
			texts = slices.AppendSeq(texts, maps.Values(ms[d].Scripts))
		}
	}
	g, err := j.graph()
	if err != nil {
		return serverRuntime{}, false
	}
	roots := slices.Concat(j.runtime, j.entries)
	for _, sp := range j.specs {
		roots = append(roots, filepath.Join(j.root, filepath.FromSlash(sp)))
	}
	for _, a := range args {
		roots = append(roots, filepath.Join(j.root, filepath.FromSlash(a)))
	}
	files, opaque := g.Reachable(roots)
	var served []string
	servedOpaque := false
	if len(args) > 0 {
		own := make([]string, len(args))
		for i, a := range args {
			own[i] = filepath.Join(j.root, filepath.FromSlash(a))
		}
		served, servedOpaque = g.Reachable(own)
	}
	j.serving, j.servingOK = serverRuntime{scripts: texts, exact: exact, files: files, opaque: opaque, served: served, servedOpaque: servedOpaque}, true
	return j.serving, true
}

func (j *judge) textOf(rel string) (string, bool) {
	if text, ok := j.texts[rel]; ok {
		return text, true
	}
	data, err := os.ReadFile(filepath.Join(j.root, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	j.texts[rel] = string(data)
	return j.texts[rel], true
}

func (j *judge) named(needles []string) bool {
	rt, ok := j.runtimeOf()
	if !ok || rt.opaque {
		return true
	}
	if slices.ContainsFunc(rt.scripts, func(t string) bool { return mentions(t, needles) }) {
		return true
	}
	for _, f := range rt.files {
		if slices.Contains(strings.Split(f, "/"), "node_modules") {
			continue
		}
		text, ok := j.textOf(f)
		if !ok || (strings.Contains(text, "import.meta.glob") && strings.Contains(text, ".md")) || mentions(text, needles) {
			return true
		}
	}
	return false
}

func mentions(text string, needles []string) bool {
	return slices.ContainsFunc(needles, func(n string) bool { return n != "" && strings.Contains(text, n) })
}

func wordChar(c byte) bool {
	return c == '_' || c == '-' || c == '.' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func namesDir(text, dir string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], dir)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(dir)
		if (i == 0 || !wordChar(text[i-1])) && (end == len(text) || !wordChar(text[end])) {
			return true
		}
		from = i + 1
	}
}

func (j *judge) vanished(rel string) string {
	gone := ""
	for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
		_, err := os.Lstat(filepath.Join(j.root, filepath.FromSlash(d)))
		if err == nil || !errors.Is(err, fs.ErrNotExist) {
			break
		}
		gone = d
	}
	return gone
}

func (j *judge) outsideApp(rel string) string {
	if !j.server.known {
		return j.keep(rel, "the web server is not known")
	}
	ms, ok := j.manifestSet()
	if !ok {
		return j.keep(rel, "a package.json could not be read")
	}
	pkg := ""
	for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
		if _, has := ms[d]; has {
			pkg = d
			break
		}
	}
	lost := false
	if pkg == "" {
		if pkg = j.vanished(rel); pkg == "" {
			return j.keep(rel, "it belongs to no nested package")
		}
		lost = true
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
			return j.keep(rel, "package "+pkg+" holds the web server or a source a spec loaded ("+d+")")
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
					return j.keep(rel, "package "+pkg+" is a workspace dependency of "+d)
				}
				queue = append(queue, dir)
			}
		}
	}
	rt, ok := j.runtimeOf()
	if !ok {
		return j.keep(rel, "the modules an end-to-end run loads could not be followed")
	}
	if rt.opaque {
		return j.keep(rel, "a module an end-to-end run loads computes an import")
	}
	texts := slices.Clone(rt.scripts)
	for _, d := range reached {
		if rt.exact {
			texts = append(texts, ms[d].Rest)
		} else {
			texts = append(texts, ms[d].Raw)
		}
	}
	dirs := []string{pkg}
	if lost && path.Dir(pkg) != "." {
		dirs = append(dirs, path.Dir(pkg))
	}
	name := ms[pkg].Name
	if slices.ContainsFunc(texts, func(t string) bool {
		return slices.ContainsFunc(dirs, func(d string) bool { return namesDir(t, d) }) || (name != "" && strings.Contains(t, name))
	}) {
		return j.keep(rel, "a script or manifest the web server uses names package "+pkg)
	}
	if j.named([]string{path.Base(pkg), pkg}) {
		return j.keep(rel, "a module an end-to-end run loads names package "+pkg)
	}
	if lost {
		return fmt.Sprintf("it lies in %s, which is gone and which the web server's application (%s) does not load, depend on or name", pkg, strings.Join(relDirs(j.root, j.server.cwds), ", "))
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
		if !ok || j.exercised(rel, specs) {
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

func (j *judge) exercised(rel string, specs []string) bool {
	if len(j.cov.Map.Exercised([]string{rel}, specs)) == 0 {
		return false
	}
	if !isTestPath(rel) || !slices.Contains(scriptExts, strings.ToLower(path.Ext(rel))) {
		return true
	}
	for _, sp := range specs {
		if slices.ContainsFunc(j.cov.Map.Specs[sp], func(id string) bool { return !strings.HasSuffix(id, "/") && cover.Matches(id, rel) }) {
			return true
		}
	}
	return false
}

var packageBuildNames = []string{"package.json", "pnpm-workspace.yaml"}

func (j *judge) workspacePatterns() ([]string, bool) {
	var out []string
	if data, err := os.ReadFile(filepath.Join(j.root, "pnpm-workspace.yaml")); err == nil {
		in := false
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "packages:"):
				in = true
			case in && strings.HasPrefix(trimmed, "- "):
				item := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")), `'"`)
				if item == "" || strings.ContainsAny(item, "#{}[]") {
					return nil, false
				}
				out = append(out, item)
			case in && trimmed != "" && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t"):
				in = false
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(j.root, "package.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return out, true
	}
	if err != nil {
		return nil, false
	}
	var doc struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil, false
	}
	if len(doc.Workspaces) > 0 {
		var list []string
		var obj struct {
			Packages []string `json:"packages"`
		}
		switch {
		case json.Unmarshal(doc.Workspaces, &list) == nil:
			out = append(out, list...)
		case json.Unmarshal(doc.Workspaces, &obj) == nil:
			out = append(out, obj.Packages...)
		default:
			return nil, false
		}
	}
	return out, true
}

func (j *judge) unusedBuildInput(rel string) bool {
	base := path.Base(rel)
	configLike := strings.HasPrefix(base, "tsconfig") || strings.Contains(base, ".config.")
	if !slices.Contains(packageBuildNames, base) && !configLike {
		return false
	}
	pkg := path.Dir(rel)
	if pkg == "." || pkg == "/" {
		return false
	}
	ms, ok := j.manifestSet()
	if _, has := ms[pkg]; !ok || (!has && j.vanished(rel) == "") {
		return false
	}
	patterns, ok := j.workspacePatterns()
	return ok && !workspaceMember(patterns, pkg)
}
