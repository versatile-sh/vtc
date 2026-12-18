package jsgraph

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"testing"
	"time"
)

type cell struct {
	Name    string            `json:"name"`
	Files   map[string]string `json:"files"`
	Links   map[string]string `json:"links"`
	Config  Config            `json:"config"`
	Changed []string          `json:"changed"`
	Tests   []string          `json:"tests"`
	Want    []string          `json:"want"`
	All     bool              `json:"all"`
	Oracle  string            `json:"oracle"`
}

var testFile = regexp.MustCompile(`\.(test|spec)\.[cm]?[jt]sx?$`)

func loadCells(t *testing.T) []cell {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "cells.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cells []cell `json:"cells"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Cells
}

func materialize(t *testing.T, files, links map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range links {
		p := filepath.Join(root, filepath.FromSlash(link))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.FromSlash(target), p); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlinks need developer mode on windows: %v", err)
			}
			t.Fatal(err)
		}
	}
	return root
}

func testsOf(files map[string]string) []string {
	var out []string
	for name := range files {
		if testFile.MatchString(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func TestCellsSelectTheExpectedTests(t *testing.T) {
	for _, c := range loadCells(t) {
		t.Run(c.Name, func(t *testing.T) {
			if c.Oracle != "same" && c.Oracle != "superset" {
				t.Fatalf("oracle %q: use same or superset", c.Oracle)
			}
			root := materialize(t, c.Files, c.Links)
			tests := c.Tests
			if tests == nil {
				tests = testsOf(c.Files)
			}
			g, err := Build(root, c.Config)
			if err != nil {
				t.Fatal(err)
			}
			got, all, reason := g.Affected(c.Changed, tests)
			if all != c.All {
				t.Fatalf("all = %v (%s), want %v", all, reason, c.All)
			}
			if all {
				if !slices.Equal(got, tests) {
					t.Fatalf("all returned %v, want every test %v", got, tests)
				}
				return
			}
			slices.Sort(got)
			want := slices.Sorted(slices.Values(c.Want))
			if !slices.Equal(got, want) && (len(got) != 0 || len(want) != 0) {
				t.Fatalf("affected = %v, want %v (%s)", got, want, reason)
			}
		})
	}
}

func TestAffectedKeepsTheOrderOfTestsAndAcceptsAbsolutePaths(t *testing.T) {
	root := materialize(t, map[string]string{
		"src/a.ts":      "export const a = 1\n",
		"src/z.test.ts": "import './a'\n",
		"src/b.test.ts": "import './a'\n",
	}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	tests := []string{"src/z.test.ts", "src/b.test.ts"}
	got, all, _ := g.Affected([]string{filepath.Join(root, "src", "a.ts")}, tests)
	if all || !slices.Equal(got, tests) {
		t.Fatalf("affected = %v all=%v, want %v in input order", got, all, tests)
	}
}

func TestNoChangeSelectsNothing(t *testing.T) {
	root := materialize(t, map[string]string{"src/a.test.js": "export {}\n"}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	got, all, _ := g.Affected(nil, []string{"src/a.test.js"})
	if all || len(got) != 0 {
		t.Fatalf("affected = %v all=%v, want none", got, all)
	}
}

func TestAnUnknownTestFailsClosed(t *testing.T) {
	root := materialize(t, map[string]string{
		"src/a.js":         "export const a = 1\n",
		"e2e/home.spec.ts": "import '../src/a'\n",
	}, nil)
	g, err := Build(root, Config{Roots: []string{"src"}, AppRoots: []string{"app"}})
	if err != nil {
		t.Fatal(err)
	}
	got, all, _ := g.Affected([]string{"src/a.js"}, []string{"e2e/home.spec.ts"})
	if all || !slices.Equal(got, []string{"e2e/home.spec.ts"}) {
		t.Fatalf("affected = %v all=%v, want the test outside the roots", got, all)
	}
}

func TestASubdirectoryRootSeesTheWorkspaceAroundIt(t *testing.T) {
	repo := materialize(t, map[string]string{
		"pnpm-lock.yaml":            "lockfileVersion: 9\n",
		"tsconfig.base.json":        "{ \"compilerOptions\": {} }\n",
		"packages/ui/package.json":  "{ \"name\": \"@app/ui\", \"main\": \"src/index.ts\" }\n",
		"packages/ui/src/index.ts":  "import './button'\n",
		"packages/ui/src/button.ts": "export {}\n",
		"apps/web/tsconfig.json":    "{ \"extends\": \"../../tsconfig.base.json\" }\n",
		"apps/web/src/a.test.ts":    "import '@app/ui'\n",
		"apps/web/src/b.test.ts":    "export {}\n",
		"apps/web/src/c.ts":         "export {}\n",
	}, map[string]string{"apps/web/node_modules/@app/ui": "../../../../packages/ui"})
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	g, err := Build(filepath.Join(repo, "apps", "web"), Config{})
	if err != nil {
		t.Fatal(err)
	}
	tests := []string{"src/a.test.ts", "src/b.test.ts"}
	got, all, reason := g.Affected([]string{filepath.Join(real, "packages", "ui", "src", "button.ts")}, tests)
	if all || !slices.Equal(got, []string{"src/a.test.ts"}) {
		t.Fatalf("edit in a sibling package: affected = %v all=%v (%s)", got, all, reason)
	}
	for _, f := range []string{"pnpm-lock.yaml", "tsconfig.base.json", filepath.Join("packages", "ui", "package.json")} {
		if _, all, reason := g.Affected([]string{filepath.Join(real, f)}, tests); !all {
			t.Errorf("change to %s outside the root: all=false (%s), want every test", f, reason)
		}
	}
	if got, all, _ := g.Affected([]string{filepath.Join(real, "README.md")}, tests); all || len(got) != 0 {
		t.Errorf("a file outside the root that nothing imports: affected = %v all=%v, want none", got, all)
	}
}

func TestAMissingExtendedConfigDegradesOnlyWhatItGoverns(t *testing.T) {
	root := materialize(t, map[string]string{
		"examples/app/tsconfig.json":     "{ \"extends\": \"./.svelte-kit/tsconfig.json\" }\n",
		"examples/app/src/main.ts":       "import './missing'\n",
		"examples/app/src/main.test.ts":  "import './main'\n",
		"examples/app/src/alias.test.ts": "import '$lib/x'\n",
		"e2e/a.ts":                       "export const a = 1\n",
		"e2e/a.spec.ts":                  "import './a'\n",
		"e2e/b.spec.ts":                  "export {}\n",
	}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	got, all, reason := g.Affected([]string{"e2e/a.ts"}, []string{"e2e/a.spec.ts", "e2e/b.spec.ts"})
	if all || !slices.Equal(got, []string{"e2e/a.spec.ts"}) {
		t.Fatalf("affected = %v all=%v (%s), want only a.spec.ts", got, all, reason)
	}
	got, all, _ = g.Affected([]string{"e2e/a.ts"}, []string{"e2e/a.spec.ts", "examples/app/src/main.test.ts", "examples/app/src/alias.test.ts"})
	if all || len(got) != 3 {
		t.Fatalf("a spec under the broken config with an unresolved import must stay: %v all=%v", got, all)
	}
}

func TestNamesFindsAScannedSourceThatMentionsAFile(t *testing.T) {
	root := materialize(t, map[string]string{
		"tests/a.spec.ts": "import './h'\nconst f = 'docs/guide.md'\n",
		"tests/h.ts":      "export {}\n",
	}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !g.Names([]string{"docs/guide.md"}) || g.Names([]string{".changeset/x.md", "README.md"}) {
		t.Fatal("Names must match docs/guide.md and not .changeset/x.md or README.md")
	}
	glob := materialize(t, map[string]string{"tests/a.spec.ts": "const m = import.meta.glob('../docs/*.md')\n"}, nil)
	g, err = Build(glob, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !g.Names([]string{".changeset/x.md"}) {
		t.Fatal("a markdown glob must name every markdown file")
	}
}

func TestBuildRejectsRootsOutsideTheRoot(t *testing.T) {
	if _, err := Build(t.TempDir(), Config{Roots: []string{"../x"}}); err == nil {
		t.Fatal("Build accepted a root outside the project")
	}
}

func TestWarmBuildMatchesColdAndSeesSameSizeEdits(t *testing.T) {
	root := materialize(t, map[string]string{
		"src/a.ts":      "import './b'\n",
		"src/b.ts":      "export {}\n",
		"src/c.ts":      "export {}\n",
		"src/a.test.ts": "import './a'\n",
	}, nil)
	past := time.Now().Add(-time.Hour)
	a := filepath.Join(root, "src", "a.ts")
	if err := os.Chtimes(a, past, past); err != nil {
		t.Fatal(err)
	}
	cfg := Config{CacheDir: t.TempDir(), Now: time.Now}
	cold, err := Build(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	warm, err := Build(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cold.files, warm.files) || !slices.EqualFunc(cold.deps, warm.deps, slices.Equal[[]int]) {
		t.Fatalf("warm graph %v %v differs from cold %v %v", warm.files, warm.deps, cold.files, cold.deps)
	}
	if entries, _ := os.ReadDir(filepath.Join(cfg.CacheDir, "jsgraph")); len(entries) != 1 {
		t.Fatalf("cache holds %d files, want 1", len(entries))
	}
	if err := os.WriteFile(a, []byte("import './c'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(a, past, past); err != nil {
		t.Fatal(err)
	}
	edited, err := Build(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, all, reason := edited.Affected([]string{"src/c.ts"}, []string{"src/a.test.ts"})
	if all || !slices.Equal(got, []string{"src/a.test.ts"}) {
		t.Fatalf("after a same-size edit with the old mtime: affected = %v all=%v (%s)", got, all, reason)
	}
}

func TestACorruptCacheIsIgnored(t *testing.T) {
	root := materialize(t, map[string]string{"src/a.test.js": "import './a'\n", "src/a.js": "export {}\n"}, nil)
	cfg := Config{CacheDir: t.TempDir()}
	if _, err := Build(root, cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(cfg.CacheDir, "jsgraph"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("cache entries %v: %v", entries, err)
	}
	if err := os.WriteFile(filepath.Join(cfg.CacheDir, "jsgraph", entries[0].Name()), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := Build(root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, all, _ := g.Affected([]string{"src/a.js"}, []string{"src/a.test.js"}); all || len(got) != 1 {
		t.Fatalf("affected = %v all=%v after a corrupt cache", got, all)
	}
}

func TestStripJSONCKeepsStringsIntact(t *testing.T) {
	in := `{"a": "http://x/*y*/", /* c */ "b": [1, 2,], // d
}`
	v, err := parseJSON(stripJSONC([]byte(in)))
	if err != nil {
		t.Fatal(err)
	}
	if v.text("a") != "http://x/*y*/" || len(v.get("b").vals) != 2 {
		t.Fatalf("parsed %+v", v)
	}
}

func TestExportsKeepConditionOrderAndPatterns(t *testing.T) {
	v, err := parseJSON([]byte(`{"./x/*": {"node": "./n/*.js", "default": "./d/*.js"}, "./y": null}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := targets(v, "./x/a", []string{"node"}); !slices.Equal(got, []string{"./n/a.js", "./d/a.js"}) {
		t.Fatalf("targets = %v", got)
	}
	if got := targets(v, "./y", nil); len(got) != 0 {
		t.Fatalf("null export resolved to %v", got)
	}
	if got := targets(v, "./z", nil); len(got) != 0 {
		t.Fatalf("unknown subpath resolved to %v", got)
	}
}

func TestSplitPackage(t *testing.T) {
	for spec, want := range map[string][2]string{
		"react":           {"react", "."},
		"react/jsx":       {"react", "./jsx"},
		"@a/b":            {"@a/b", "."},
		"@a/b/c/d":        {"@a/b", "./c/d"},
		"lodash/fp/curry": {"lodash", "./fp/curry"},
	} {
		name, sub := splitPackage(spec)
		if name != want[0] || sub != want[1] {
			t.Errorf("splitPackage(%q) = %q, %q; want %q, %q", spec, name, sub, want[0], want[1])
		}
	}
}

func TestInputsIsTheForwardClosure(t *testing.T) {
	root := materialize(t, map[string]string{
		"node_modules/lib/index.js": "module.exports = 1\n",
		".git/HEAD":                 "ref: refs/heads/main\n",
		"package-lock.json":         "{}\n",
		"src/a.ts":                  "import './b'\nimport 'lib'\n",
		"src/b.ts":                  "import data from './data.json'\n",
		"src/data.json":             "{}\n",
		"src/c.ts":                  "export {}\n",
		"src/a.test.ts":             "import './a'\n",
		"src/opaque.ts":             "export const load = (n) => require(n)\n",
		"src/opaque.test.ts":        "import './opaque'\n",
		"src/missing.test.ts":       "import './gone'\n",
		"src/deep.test.ts":          "import './a'\nimport './opaque'\n",
	}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	files, complete := g.Inputs(filepath.Join(root, "src", "a.test.ts"))
	if !complete || !slices.Equal(files, []string{"package-lock.json", "src/a.ts", "src/b.ts", "src/data.json"}) {
		t.Fatalf("Inputs = %v complete=%v", files, complete)
	}
	for _, f := range []string{"src/opaque.test.ts", "src/missing.test.ts", "src/deep.test.ts", "src/opaque.ts", "src/data.json", "src/unknown.test.ts"} {
		if _, complete := g.Inputs(f); complete {
			t.Errorf("Inputs(%s) complete, want incomplete", f)
		}
	}
}

func TestInputsCoverEveryRunAllInput(t *testing.T) {
	root := materialize(t, map[string]string{
		".git/HEAD":                        "ref: refs/heads/main\n",
		"package.json":                     "{ \"name\": \"x\" }\n",
		"package-lock.json":                "{}\n",
		"tsconfig.json":                    "{}\n",
		"jest.config.js":                   "module.exports = {}\n",
		"jest.setup.ts":                    "import './test/helper'\n",
		"test/helper.ts":                   "export {}\n",
		"__mocks__/fs.js":                  "module.exports = {}\n",
		"src/__snapshots__/a.test.ts.snap": "exports[`a 1`] = `1`;\n",
		"src/a.test.ts":                    "export {}\n",
		"src/b.test.ts":                    "export {}\n",
	}, nil)
	g, err := Build(root, Config{Global: []string{"jest.setup.ts"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"__mocks__/fs.js", "jest.config.js", "jest.setup.ts", "package-lock.json", "package.json",
		"src/__snapshots__/a.test.ts.snap", "test/helper.ts", "tsconfig.json",
	}
	files, complete := g.Inputs("src/a.test.ts")
	if !complete || !slices.Equal(files, want) {
		t.Fatalf("Inputs = %v complete=%v, want %v", files, complete, want)
	}
	for _, f := range want {
		if _, all, reason := g.Affected([]string{f}, []string{"src/a.test.ts", "src/b.test.ts"}); !all && f != "src/__snapshots__/a.test.ts.snap" {
			t.Errorf("Affected(%s) did not run everything (%s), yet it is a shared input", f, reason)
		}
	}
	if files, _ := g.Inputs("src/b.test.ts"); slices.Contains(files, "src/__snapshots__/a.test.ts.snap") {
		t.Errorf("Inputs of b holds the snapshot of a: %v", files)
	}
}

func TestInputsIsIncompleteWithPackagesButNoLockfile(t *testing.T) {
	root := materialize(t, map[string]string{
		".git/HEAD":                 "ref: refs/heads/main\n",
		"node_modules/lib/index.js": "module.exports = 1\n",
		"src/a.test.js":             "require('lib')\n",
	}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, complete := g.Inputs("src/a.test.js"); complete {
		t.Fatal("inputs without a lockfile pinning the imported package are complete")
	}
}

func TestInputsIsIncompleteOutsideTheRootAndOnABrokenConfig(t *testing.T) {
	repo := materialize(t, map[string]string{
		"shared/util.ts":         "export {}\n",
		"apps/web/src/a.test.ts": "import '../../../shared/util'\n",
	}, nil)
	g, err := Build(filepath.Join(repo, "apps", "web"), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, complete := g.Inputs("src/a.test.ts"); complete {
		t.Error("a test importing outside the root has complete inputs")
	}
	broken, err := Build(filepath.Join(repo, "apps", "web"), Config{ModuleNameMapper: []Mapping{{Pattern: `(?=x)`, Targets: []string{"y"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, complete := broken.Inputs("src/a.test.ts"); complete {
		t.Error("a graph with an unsupported mapper has complete inputs")
	}
}

func TestToolConfigsAreKnownByName(t *testing.T) {
	for rel, want := range map[string]bool{
		"jest.config.ts": true, "apps/web/jest.config.mjs": true, ".babelrc": true, ".babelrc.json": true,
		"babel.config.cjs": true, "playwright.config.ts": true, "vitest.config.mts": true, "vite.config.js": true,
		"tsconfig.app.json": true, "jsconfig.json": true, ".swcrc": true,
		"src/jest.setup.ts": false, "src/config.ts": false, "src/babel.ts": false,
	} {
		if got := isToolConfig(rel); got != want {
			t.Errorf("isToolConfig(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestIgnoredGlobs(t *testing.T) {
	s := settings{ignore: []string{"*.md", "docs/**", "e2e/*.txt"}}
	for rel, want := range map[string]bool{
		"README.md": true, "a/b/NOTES.md": true, "docs": true, "docs/x/y.ts": true,
		"e2e/a.txt": true, "e2e/a/b.txt": false, "src/a.ts": false, "documents/a": false,
	} {
		if got := s.ignored(rel); got != want {
			t.Errorf("ignored(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestMapperRewritesJSGroupReferences(t *testing.T) {
	s, err := Config{ModuleNameMapper: []Mapping{{Pattern: `^@/(.*)$`, Targets: []string{"<rootDir>/src/$1x"}}}}.settle("/r")
	if err != nil {
		t.Fatal(err)
	}
	m := s.mappers[0]
	if got := m.names("@/a"); !slices.Equal(got, []string{"/r/src/ax"}) {
		t.Fatalf("names = %q, want [/r/src/ax]", got)
	}
	if got := m.names("x/@/a"); got != nil {
		t.Fatalf("a spec the pattern does not match mapped to %q", got)
	}
}

func TestMapperReplacesTheWholeSpecifier(t *testing.T) {
	s, err := Config{ModuleNameMapper: []Mapping{{Pattern: `\.css$`, Targets: []string{"style-stub", "$9$1"}}}}.settle("/r")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.mappers[0].names("./button.css"); !slices.Equal(got, []string{"style-stub", ""}) {
		t.Fatalf("names = %q, want [style-stub \"\"]", got)
	}
}

func TestReachableFollowsImportsFromTheRootsOnly(t *testing.T) {
	root := materialize(t, map[string]string{
		"src/a.ts":       "import './b'\nexport const a = 1\n",
		"src/b.ts":       "export const b = 1\n",
		"scripts/c.mjs":  "export const c = 1\n",
		"public/data.js": "export const d = 1\n",
		"notes.json":     "{}\n",
	}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	got, opaque := g.Reachable([]string{filepath.Join(root, "src", "a.ts"), "notes.json", "missing.ts"})
	if opaque || !slices.Equal(got, []string{"notes.json", "src/a.ts", "src/b.ts"}) {
		t.Fatalf("reachable = %v opaque=%v", got, opaque)
	}
}

func TestReachableIsOpaqueWhenARootedModuleComputesAnImport(t *testing.T) {
	root := materialize(t, map[string]string{
		"src/a.ts": "export const load = (n: string) => import(n)\n",
		"src/b.ts": "export const b = 1\n",
	}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, opaque := g.Reachable([]string{"src/a.ts"}); !opaque {
		t.Fatal("a computed import must make the closure opaque")
	}
	if _, opaque := g.Reachable([]string{"src/b.ts"}); opaque {
		t.Fatal("a closure without it is not opaque")
	}
}

func TestASnapshotThatBelongsToNoFileRunsEveryTest(t *testing.T) {
	root := materialize(t, map[string]string{"a.test.js": "1\n", "b.test.js": "1\n", "__snapshots__/a.test.js.snap": "", "__snapshots__/gone.test.js.snap": ""}, nil)
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	tests := []string{"a.test.js", "b.test.js"}
	if got, all, _ := g.Affected([]string{"__snapshots__/a.test.js.snap"}, tests); all || !slices.Equal(got, tests[:1]) {
		t.Errorf("a snapshot of a test: %q, all %v", got, all)
	}
	if _, all, _ := g.Affected([]string{"__snapshots__/gone.test.js.snap"}, tests); !all {
		t.Error("a snapshot without its test must run every file, as Jest fails for it")
	}
}
