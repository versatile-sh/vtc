package playwright_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
)

func servedTree(t *testing.T, scripts string) string {
	t.Helper()
	root := coverageTree(t)
	body := `{"name":"e2e"}`
	if scripts != "" {
		body = `{"name":"e2e","scripts":` + scripts + `}`
	}
	for name, content := range map[string]string{"server.mjs": "export {}\n", "package.json": body} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func reachedServed(t *testing.T, root, command string, build *playwright.BuildState, specs map[string][]string, since []string, changed ...string) playwright.Reach {
	t.Helper()
	pw, err := playwright.New(reachRunner{root: root, server: map[string]any{"command": command}})
	if err != nil {
		t.Fatal(err)
	}
	abs := make([]string, len(changed))
	for i, c := range changed {
		abs[i] = filepath.Join(root, filepath.FromSlash(c))
	}
	cov := &playwright.Coverage{Map: cover.Map{Commit: "m", Specs: specs}, Root: root, Changed: since, Build: build}
	r, err := pw.ReachedBy(context.Background(), root, nil, "base", abs, playwright.Graph{CacheDir: t.TempDir()}, cov)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func identical() *playwright.BuildState {
	return &playwright.BuildState{Same: true, Oldest: time.Now().Add(time.Hour)}
}

func TestReachedByAnIdenticalBuildLeavesOutAnExercisedApplicationFile(t *testing.T) {
	root := servedTree(t, "")
	r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{"src/app.ts"}, "src/app.ts")
	if r.All || len(r.Listing.Tests) != 0 {
		t.Fatalf("the served build did not change, so no spec is reached: %+v", r)
	}
	if len(r.Skipped) != 1 || r.Skipped[0].File != "src/app.ts" || !strings.Contains(r.Skipped[0].Reason, "served build") {
		t.Fatalf("the left-out file must be listed with its reason: %+v", r.Skipped)
	}
}

func TestReachedByAnIdenticalBuildLeavesOutAnApplicationFileNoSpecExercised(t *testing.T) {
	root := servedTree(t, "")
	r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{"src/new.ts", "src/app.ts"}, "src/new.ts", "src/app.ts")
	if r.All || len(r.Listing.Tests) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByAnIdenticalBuildStillFollowsAChangedSpecHelper(t *testing.T) {
	root := servedTree(t, "")
	r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{"tests/helpers/login.ts", "src/app.ts"}, "tests/helpers/login.ts", "src/app.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts"}) {
		t.Fatalf("the helper reaches its importers whatever the build says: %+v", r)
	}
}

func TestReachedByAnIdenticalBuildKeepsEveryFileTheBuildCannotVouchFor(t *testing.T) {
	root := servedTree(t, "")
	for _, c := range []string{"pnpm-lock.yaml", "tsconfig.json", "server.mjs", "tests/fixtures/one.json"} {
		r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{c}, c)
		if !r.All {
			t.Errorf("%s: a file that reaches a test without the build must run every test: %+v", c, r)
		}
	}
}

func TestReachedByAnIdenticalBuildKeepsAnAssetASpecCanReadFromDisk(t *testing.T) {
	root := servedTree(t, "")
	if err := os.MkdirAll(filepath.Join(root, "src", "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "images", "photo.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{"src/images/photo.jpg"}, "src/images/photo.jpg")
	if !r.All || len(r.Skipped) != 0 {
		t.Fatalf("an image no coverage record names may be read by any spec, whatever the build says: %+v", r)
	}
}

func TestReachedByAnIdenticalBuildKeepsACodeFileATestDirectoryFileNames(t *testing.T) {
	root := servedTree(t, "")
	if err := os.WriteFile(filepath.Join(root, "tests", "d.spec.ts"), []byte("readFileSync('src/new.ts')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{"src/new.ts"}, "src/new.ts")
	if !r.All || len(r.Skipped) != 0 {
		t.Fatalf("a spec may read a file its text names from disk, whatever the build says: %+v", r)
	}
}

func TestReachedByAnIdenticalBuildKeepsAFileAHelperOutsideTheTestDirectoriesNames(t *testing.T) {
	root := servedTree(t, "")
	for name, body := range map[string]string{
		"support/reader.ts": "export const read = () => readFileSync('src/new.ts')\n",
		"tests/a.spec.ts":   "import { login } from './helpers/login'\nimport { read } from '../support/reader'\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{"src/new.ts"}, "src/new.ts")
	if !r.All || len(r.Skipped) != 0 {
		t.Fatalf("a module a spec imports may read the file from disk, whatever the build says: %+v", r)
	}
}

func TestReachedByAnIdenticalBuildKeepsAFileInAFolderATestNames(t *testing.T) {
	root := servedTree(t, "")
	if err := os.MkdirAll(filepath.Join(root, "src", "themes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "themes", "dark.css"), []byte("a{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tests", "d.spec.ts"), []byte("readdirSync('src/themes')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{"src/themes/dark.css"}, "src/themes/dark.css")
	if !r.All || len(r.Skipped) != 0 {
		t.Fatalf("a spec that lists a folder may read any file of it: %+v", r)
	}
}

func TestReachedByAnIdenticalBuildKeepsAFileUnderAFolderATestListsRecursively(t *testing.T) {
	root := servedTree(t, "")
	if err := os.MkdirAll(filepath.Join(root, "src", "themes", "dark"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "themes", "dark", "a.css"), []byte("a{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tests", "d.spec.ts"), []byte("readdirSync('src/themes', {recursive: true})\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := reachedServed(t, root, "node server.mjs", identical(), recorded(), []string{"src/themes/dark/a.css"}, "src/themes/dark/a.css")
	if !r.All || len(r.Skipped) != 0 {
		t.Fatalf("a spec that lists a folder recursively may read any file under it: %+v", r)
	}
}

func TestReachedByAnIdenticalBuildKeepsADeletedFile(t *testing.T) {
	root := servedTree(t, "")
	specs := recorded()
	specs["tests/a.spec.ts"] = append(specs["tests/a.spec.ts"], "src/gone.ts")
	r := reachedServed(t, root, "node server.mjs", identical(), specs, []string{"src/gone.ts"}, "src/gone.ts")
	if !r.All || !strings.Contains(r.Reason, "gone") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByAnIdenticalBuildIsNotTrustedForAFileEditedAfterTheBuild(t *testing.T) {
	root := servedTree(t, "")
	stale := &playwright.BuildState{Same: true, Oldest: time.Now().Add(-time.Hour)}
	r := reachedServed(t, root, "node server.mjs", stale, recorded(), []string{"src/app.ts"}, "src/app.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "c.spec.ts"}) {
		t.Fatalf("a build older than the edit falls back to the specs that exercised the file: %+v", r)
	}
}

func TestReachedByAnIdenticalBuildIsNotTrustedWhenTheWebServerMayBuild(t *testing.T) {
	root := servedTree(t, `{"build":"vite build","serve":"node server.mjs"}`)
	r := reachedServed(t, root, "npm run serve", identical(), recorded(), []string{"src/new.ts"}, "src/new.ts")
	if r.All || len(r.Listing.Tests) != 0 {
		t.Fatalf("a web server that only serves leaves the build as the judge: %+v", r)
	}
	r = reachedServed(t, root, "npm run build && node server.mjs", identical(), recorded(), []string{"src/new.ts"}, "src/new.ts")
	if !r.All || !strings.Contains(r.Reason, "web server's command may build") {
		t.Fatalf("a web server that builds first: %+v", r)
	}
}

func TestReachedByABuildThatDiffersFallsBackToTheRecordedFiles(t *testing.T) {
	root := servedTree(t, "")
	differs := &playwright.BuildState{Why: "the build differs from the one the coverage was recorded on in assets/main.js"}
	r := reachedServed(t, root, "node server.mjs", differs, recorded(), []string{"src/app.ts"}, "src/app.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "c.spec.ts"}) {
		t.Fatalf("got %+v", r)
	}
	r = reachedServed(t, root, "node server.mjs", differs, recorded(), []string{"src/new.ts"}, "src/new.ts")
	if !r.All || !strings.Contains(r.Reason, "build identity: the build differs") {
		t.Fatalf("the reason must say why the build was not used: %+v", r)
	}
}

func reachedLoads(t *testing.T, root string, build *playwright.BuildState, loads map[string][]string, since []string, changed ...string) playwright.Reach {
	t.Helper()
	pw, err := playwright.New(reachRunner{root: root, server: map[string]any{"command": "node server.mjs"}})
	if err != nil {
		t.Fatal(err)
	}
	abs := make([]string, len(changed))
	for i, c := range changed {
		abs[i] = filepath.Join(root, filepath.FromSlash(c))
	}
	cov := &playwright.Coverage{Map: cover.Map{Commit: "m", Specs: recorded(), Loads: loads}, Root: root, Changed: since, Build: build}
	r, err := pw.ReachedBy(context.Background(), root, nil, "base", abs, playwright.Graph{CacheDir: t.TempDir()}, cov)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func loadsOf() map[string][]string {
	return map[string][]string{
		"tests/a.spec.ts":     {"assets/main.js", "assets/vendor.js"},
		"tests/b.spec.ts":     {"assets/vendor.js"},
		"tests/c.spec.ts":     {"assets/main.js"},
		"tests/setup.spec.ts": {"assets/vendor.js"},
	}
}

func scriptsChanged(paths ...string) *playwright.BuildState {
	return &playwright.BuildState{Scripts: true, Changed: paths, Oldest: time.Now().Add(time.Hour)}
}

func TestReachedByScriptsThatChangedSelectsTheSpecsWhosePagesLoadedThem(t *testing.T) {
	root := servedTree(t, "")
	r := reachedLoads(t, root, scriptsChanged("assets/main.js"), loadsOf(), []string{"src/app.ts"}, "src/app.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "c.spec.ts"}) {
		t.Fatalf("the specs that loaded main.js: %+v", r)
	}
}

func TestReachedByAScriptNoPageLoadedSelectsNoSpec(t *testing.T) {
	root := servedTree(t, "")
	r := reachedLoads(t, root, scriptsChanged("esm/dist/Lexical.dev.js"), loadsOf(), []string{"src/app.ts"}, "src/app.ts")
	if r.All || len(r.Listing.Tests) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByScriptsThatChangedSelectsASpecWithNoRecordOfItsScripts(t *testing.T) {
	root := servedTree(t, "")
	loads := loadsOf()
	delete(loads, "tests/b.spec.ts")
	r := reachedLoads(t, root, scriptsChanged("assets/main.js"), loads, []string{"src/app.ts"}, "src/app.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts", "c.spec.ts"}) {
		t.Fatalf("a spec that cannot say what it loaded must run: %+v", r)
	}
}

func TestReachedByScriptsThatChangedAddsNothingWhenNoApplicationFileChanged(t *testing.T) {
	root := servedTree(t, "")
	r := reachedLoads(t, root, scriptsChanged("assets/main.js"), loadsOf(), []string{"tests/helpers/login.ts"}, "tests/helpers/login.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts"}) {
		t.Fatalf("only the importers of the helper: %+v", r)
	}
}
