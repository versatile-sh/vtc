package jest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/core/cache"
	"github.com/versatile-sh/vtc/internal/fingerprint"
	"github.com/versatile-sh/vtc/internal/jsgraph"
	"github.com/versatile-sh/vtc/internal/resultcache"
	"github.com/versatile-sh/vtc/port"
)

// Listing is what the vtc sequencer sends from inside Jest: the tests, the resolved project configs, the global
// config and its bail, the project files Jest has loaded (its config and what that requires), and the Jest and Node versions.
type Listing struct {
	Paths   []string          `json:"paths"`
	Configs []json.RawMessage `json:"configs"`
	Global  json.RawMessage   `json:"global"`
	Loaded  []string          `json:"loaded"`
	Bail    int               `json:"bail"`
	Version string            `json:"version"`
	Node    string            `json:"node"`
	Arch    string            `json:"arch"`
	// Whole says Jest runs every listed file, so that no reporter misses one.
	Whole bool `json:"-"`
}

// Imports names the project files a test file reaches and whether every import of it resolved.
type Imports func(test string) (files []string, complete bool)

// Project is the part of one resolved Jest project config that keys results and resolves imports.
type Project struct {
	RootDir              string            `json:"rootDir"`
	Roots                []string          `json:"roots"`
	ModuleDirectories    []string          `json:"moduleDirectories"`
	ModuleFileExtensions []string          `json:"moduleFileExtensions"`
	ModuleNameMapper     []json.RawMessage `json:"moduleNameMapper"`
	SetupFiles           []string          `json:"setupFiles"`
	SetupFilesAfterEnv   []string          `json:"setupFilesAfterEnv"`
	GlobalSetup          string            `json:"globalSetup"`
	GlobalTeardown       string            `json:"globalTeardown"`
	SnapshotResolver     string            `json:"snapshotResolver"`
	Runner               string            `json:"runner"`
	TestEnvironment      string            `json:"testEnvironment"`
	Resolver             string            `json:"resolver"`
	Transform            json.RawMessage   `json:"transform"`
	Haste                haste             `json:"haste"`
	raw                  json.RawMessage
}

var (
	errOneProject = errors.New("the result cache needs exactly one Jest project")
	toolConfigs   = []string{
		"babel.config.js", "babel.config.cjs", "babel.config.mjs", "babel.config.json", "babel.config.cts", "babel.config.ts",
		".babelrc", ".babelrc.js", ".babelrc.cjs", ".babelrc.mjs", ".babelrc.json", ".swcrc", "tsconfig.json",
	}
	jestConfigs = []string{
		"jest.config.js", "jest.config.cjs", "jest.config.mjs", "jest.config.ts", "jest.config.cts", "jest.config.mts",
	}
	lockFiles = []string{
		"package.json", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb",
	}
	factFlags = map[string]bool{
		"--json": true, "--outputFile": true, "--shard": true, "--testSequencer": true, "--reporters": true,
		"--maxWorkers": true, "-w": true,
	}
)

type haste struct {
	DefaultPlatform string   `json:"defaultPlatform"`
	ImplModulePath  string   `json:"hasteImplModulePath"`
	Platforms       []string `json:"platforms"`
}

func (p Project) unresolvable() string {
	switch {
	case p.SnapshotResolver != "":
		return "a custom snapshotResolver names snapshots vtc cannot find"
	case p.Resolver != "":
		return "a custom resolver decides what an import names"
	case p.Haste.DefaultPlatform != "" || p.Haste.ImplModulePath != "" || len(p.Haste.Platforms) > 0:
		return "the haste config names files by platform or by a name of their own"
	}
	return ""
}

// SoleProject decodes the one project config of a listing; several projects, or a config that resolves imports or snapshots in a way
// of its own, are refused.
func SoleProject(l Listing) (Project, error) {
	if len(l.Configs) != 1 {
		return Project{}, fmt.Errorf("%w, not %d", errOneProject, len(l.Configs))
	}
	var p Project
	if err := json.Unmarshal(l.Configs[0], &p); err != nil {
		return Project{}, fmt.Errorf("jest project config: %w", err)
	}
	if why := p.unresolvable(); why != "" {
		return Project{}, errors.New(why)
	}
	p.raw = l.Configs[0]
	return p, nil
}

// Graph is the jsgraph configuration of the project under root: its roots and module settings, with every project module the
// config names as a global input; AppRoots stays the whole root, since a test may read a module its imports do not reach.
func (p Project) Graph(root, cacheDir string, now port.Clock) (jsgraph.Config, error) {
	cfg := jsgraph.Config{
		Extensions:        p.ModuleFileExtensions,
		ModuleDirectories: p.ModuleDirectories,
		CacheDir:          cacheDir,
		Now:               now,
	}
	for _, r := range p.Roots {
		rel, err := under(root, r)
		if err != nil {
			return jsgraph.Config{}, err
		}
		cfg.Roots = append(cfg.Roots, rel)
	}
	global, err := p.Modules(root)
	if err != nil {
		return jsgraph.Config{}, err
	}
	cfg.Global = global
	for _, raw := range p.ModuleNameMapper {
		var pair []json.RawMessage
		if err := json.Unmarshal(raw, &pair); err != nil || len(pair) != 2 {
			return jsgraph.Config{}, fmt.Errorf("jest moduleNameMapper entry %s is not a pair", raw)
		}
		var m jsgraph.Mapping
		if err := json.Unmarshal(pair[0], &m.Pattern); err != nil {
			return jsgraph.Config{}, fmt.Errorf("jest moduleNameMapper pattern: %w", err)
		}
		var one string
		if json.Unmarshal(pair[1], &one) == nil {
			m.Targets = []string{one}
		} else if err := json.Unmarshal(pair[1], &m.Targets); err != nil {
			return jsgraph.Config{}, fmt.Errorf("jest moduleNameMapper target: %w", err)
		}
		cfg.ModuleNameMapper = append(cfg.ModuleNameMapper, m)
	}
	return cfg, nil
}

func (p Project) setup() []string {
	out := slices.Concat(p.SetupFiles, p.SetupFilesAfterEnv)
	for _, f := range []string{p.GlobalSetup, p.GlobalTeardown} {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

var runEnv = []string{"VTC_RESULTS", "VTC_JEST_EXE", "VTC_JEST_REQUEST"}

// UserEnv is environ without the variables vtc sets anew for every Jest process it starts (its request and result
// paths, the jest-junit output), so two runs of one environment key alike.
func UserEnv(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(runEnv, func(n string) bool { return strings.EqualFold(n, k) }) || strings.HasPrefix(k, "JEST_JUNIT_")
	})
}

func under(root, p string) (string, error) {
	return RelPath(root, p)
}

// RelPath names the absolute path p relative to root, matching either side through its symlinks (Jest reports real paths,
// so /var/x and /private/var/x on macOS are one file); a path outside root is an error.
func RelPath(root, p string) (string, error) {
	dirs, err := roots(root)
	if err != nil {
		return "", err
	}
	cands := []string{filepath.Clean(p)}
	if real, err := filepath.EvalSymlinks(p); err == nil && real != cands[0] {
		cands = append(cands, real)
	}
	for _, c := range cands {
		for _, d := range dirs {
			if rel, err := filepath.Rel(d, c); err == nil && (rel == "." || filepath.IsLocal(rel)) {
				return filepath.ToSlash(rel), nil
			}
		}
	}
	return "", fmt.Errorf("jest path %s is outside the project %s", p, root)
}

// Facts are the run-wide result-cache inputs of a Jest run under root: versions, the configs and every project file
// they name with its imports, the lockfile, the values of environ, the run-shaping arguments and bail.
func Facts(root string, l Listing, p Project, imports Imports, args, environ []string) (resultcache.Facts, error) {
	tree := fingerprint.Tree{Root: root}
	if reason := p.refused(); reason != "" {
		return resultcache.Facts{}, fmt.Errorf("%w: %s", resultcache.ErrUncacheable, reason)
	}
	global, err := globalDigest(root, l.Global, l.Whole)
	if err != nil {
		return resultcache.Facts{}, err
	}
	config, err := configDigest(tree, p, imports)
	if err != nil {
		return resultcache.Facts{}, err
	}
	types, err := p.ambientTypes(root)
	if err != nil {
		return resultcache.Facts{}, err
	}
	lock, err := present(tree, lockFiles)
	if err != nil {
		return resultcache.Facts{}, err
	}
	f := resultcache.Facts{
		Tool:      resultcache.Jest,
		Version:   l.Version,
		Config:    cache.Digest([]byte(config + "\n" + global + "\n" + types)),
		Env:       resultcache.EnvKey(environ),
		Args:      FactArgs(args),
		StopAfter: l.Bail,
	}
	if l.Node != "" && l.Arch != "" {
		f.Runtime = l.Node + " " + l.Arch
	}
	if slices.ContainsFunc(lock, func(d cache.File) bool { return d.Path != "package.json" }) {
		ambient, err := resultcache.Ambient(root)
		if err != nil {
			return resultcache.Facts{}, err
		}
		f.Lockfile = cache.Digest([]byte(digestFiles(lock) + "\n" + ambient))
	}
	return f, nil
}

// FactArgs drops the arguments that only select tests or shape output (--json, --outputFile, --shard, reporters,
// the sequencer, workers), keeping the ones that change what a test file does.
func FactArgs(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		name, _, valued := strings.Cut(args[i], "=")
		if !factFlags[name] {
			out = append(out, args[i])
			continue
		}
		if !valued && name != "--json" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i++
		}
	}
	return out
}

func configDigest(tree fingerprint.Tree, p Project, imports Imports) (string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(p.raw, &top); err != nil {
		return "", fmt.Errorf("jest project config: %w", err)
	}
	delete(top, "id")
	delete(top, "cacheDirectory")
	canon, err := json.Marshal(top)
	if err != nil {
		return "", err
	}
	named := map[string]bool{}
	for _, rel := range p.named(tree.Root) {
		named[rel] = true
	}
	modules, err := p.Modules(tree.Root)
	if err != nil {
		return "", err
	}
	reader := &FileReader{Root: tree.Root}
	for _, rel := range modules {
		if named[rel] = true; !source(rel) {
			continue
		}
		files, complete := imports(rel)
		if reader.Open(append(slices.Clone(files), rel)...) {
			return "", fmt.Errorf("%w: %s, which the Jest config names, depends on more than files", resultcache.ErrUncacheable, rel)
		}
		if !complete {
			return "", fmt.Errorf("%w: the imports of %s, which the Jest config names, are not fully resolved", resultcache.ErrUncacheable, rel)
		}
		for _, f := range files {
			named[f] = true
		}
	}
	extra, err := present(tree, toolConfigs)
	if err != nil {
		return "", err
	}
	_, outside, err := p.toolParts(tree.Root)
	if err != nil {
		return "", err
	}
	for _, rel := range outside {
		raw, err := readIn(tree.Root, rel)
		if err != nil {
			return "", err
		}
		extra = append(extra, cache.File{Path: rel, Digest: cache.Digest(raw)})
	}
	mocks, err := mockFiles(tree, p.Roots)
	if err != nil {
		return "", err
	}
	files := slices.Concat(extra, mocks)
	for _, rel := range slices.Sorted(maps.Keys(named)) {
		d, err := tree.File(rel)
		if err != nil {
			return "", err
		}
		files = append(files, d)
	}
	rooted := strings.ReplaceAll(string(canon), jsonString(tree.Root), "<rootDir>")
	return cache.Digest([]byte(rooted + "\n" + digestFiles(files))), nil
}

func mockFiles(tree fingerprint.Tree, roots []string) ([]cache.File, error) {
	seen := map[string]bool{}
	var out []cache.File
	for _, r := range roots {
		base, err := under(tree.Root, r)
		if err != nil {
			return nil, err
		}
		err = filepath.WalkDir(filepath.Join(tree.Root, filepath.FromSlash(base)), func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(tree.Root, p)
			if err != nil || !d.Type().IsRegular() || seen[rel] || !slices.Contains(strings.Split(filepath.ToSlash(rel), "/"), "__mocks__") {
				return err
			}
			seen[rel] = true
			digest, err := tree.File(filepath.ToSlash(rel))
			if err != nil {
				return err
			}
			out = append(out, digest)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func jsonString(s string) string {
	raw, _ := json.Marshal(s)
	return strings.Trim(string(raw), `"`)
}

func vendored(rel string) bool {
	return slices.Contains(strings.Split(rel, "/"), "node_modules")
}

func present(tree fingerprint.Tree, names []string) ([]cache.File, error) {
	var out []cache.File
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(tree.Root, name)); errors.Is(err, os.ErrNotExist) {
			continue
		}
		d, err := tree.File(path.Clean(name))
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

func digestFiles(files []cache.File) string {
	raw, _ := json.Marshal(files)
	return cache.Digest(raw)
}

func importOf(modules string) string {
	return `(?:\(\s*|\bfrom\s*|\bimport\s*)["'` + "`" + `](?:node:)?(?:` + modules + `)["'` + "`]"
}

var (
	fileReads = regexp.MustCompile(importOf(`fs|fs/promises|fs-extra|graceful-fs|child_process|dotenv(?:/config)?|worker_threads|module|vm|cluster|inspector|execa|cross-spawn|glob|fast-glob`) +
		`|\b(?:getBuiltinModule|loadEnvFile|_linkedBinding|dlopen)\b|\bprocess\.binding\b`)
	openEnds = regexp.MustCompile(importOf(`https?|http2|net|tls|dgram|dns|dns/promises|undici|axios|node-fetch|cross-fetch|got|superagent|supertest|ws|pg|mysql2?|mongodb|redis|ioredis|os`) +
		`|\b(?:fetch|WebSocket|EventSource|XMLHttpRequest)\s*\(` +
		`|\bDate\s*\.\s*now\b|\bnew\s+Date\b\s*(?:\(\s*\)|[^\s(]|$)|=\s*Date\b|\bperformance\s*\.\s*now\b|\bhrtime\b` +
		`|\bMath\s*\.\s*random\b|=\s*Math\b|\brandom(?:UUID|Bytes|Int|Fill|FillSync)\b|\bgetRandomValues\b` +
		`|\bexitCode\b|\bprocess\s*\.\s*(?:exit|chdir|kill)\b|\bunhandledRejection\b` +
		`|\b(?:(?:GITHUB|RUNNER|ACTIONS|CI|BUILDKITE|CIRCLE)_[A-Z0-9_]+|HOSTNAME|TMPDIR|BUILD_(?:ID|NUMBER|URL)|\w*_OUTPUT_\w*)\b`)
)

// FileReader reports, once per file, what a source file under root uses that its imports do not name.
type FileReader struct {
	Root string
	seen map[string]uses
}

var (
	environmentOf = regexp.MustCompile(`@jest-environment\s+(\S+)`)
	runnerEnvs    = []string{"node", "jsdom", "jest-environment-node", "jest-environment-jsdom"}
	envUse        = regexp.MustCompile(`\bprocess\s*(?:\?\.|\.)\s*env\b`)
	envByName     = regexp.MustCompile(`^\s*(?:(?:\?\.|\.)\s*[A-Za-z_$]|(?:\?\.\s*)?\[\s*(?:'[^'\\]*'|"[^"\\]*")\s*\])`)
	processValue  = regexp.MustCompile(`[=({,\[]\s*process\s*[;,)\]}\[\n]|\bprocess\s*\[|["'](?:node:)?process["']`)
	volatileNamed = regexp.MustCompile(`\benv\s*(?:\?\.|\.|(?:\?\.\s*)?\[\s*['"])\s*(?:(?:` + strings.Join(resultcache.VolatilePrefixes, "|") + `)\w*|(?:` + strings.Join(resultcache.VolatileEnv, "|") + `)\b)`)
)

type uses struct {
	files, ends bool
}

func (r *FileReader) uses(f string) uses {
	u, ok := r.seen[f]
	if !ok {
		raw, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(f)))
		u = uses{files: err != nil || fileReads.Match(raw) || ownEnvironment(raw), ends: openEnds.Match(raw) || volatileNamed.Match(raw) || computedEnv(raw)}
		if r.seen == nil {
			r.seen = map[string]uses{}
		}
		r.seen[f] = u
	}
	return u
}

func computedEnv(raw []byte) bool {
	return processValue.Match(raw) || slices.ContainsFunc(envUse.FindAllIndex(raw, -1), func(at []int) bool { return !envByName.Match(raw[at[1]:]) })
}

func ownEnvironment(raw []byte) bool {
	m := environmentOf.FindSubmatch(raw)
	return m != nil && !slices.Contains(runnerEnvs, string(m[1]))
}

// Reads reports whether a source module among files may read files or start processes: it names a module that does, or cannot be read.
func (r *FileReader) Reads(files ...string) bool {
	return slices.ContainsFunc(files, func(f string) bool { return source(f) && r.uses(f).files })
}

var configReads = regexp.MustCompile(`\b(?:readFile|readJson|readdir|exists|opendir|createReadStream|glob|exec|spawn|fork)\w*\s*\(`)

// ConfigReads reports whether the Jest config at file reads more than .swcrc, whose change runs every test by itself.
func (r *FileReader) ConfigReads(file string) bool {
	raw, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(file)))
	if err != nil {
		return true
	}
	for line := range strings.Lines(string(raw)) {
		if configReads.MatchString(line) && !strings.Contains(line, ".swcrc") {
			return true
		}
	}
	return false
}

// Open reports whether a source module among files depends on more than files and variables: it reads files on its own, asks a
// server, the clock or chance, ends the process or names a variable that changes from run to run.
func (r *FileReader) Open(files ...string) bool {
	return r.Reads(files...) || slices.ContainsFunc(files, func(f string) bool { return source(f) && r.uses(f).ends })
}
