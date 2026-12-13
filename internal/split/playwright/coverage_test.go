package playwright_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
	"github.com/versatile-sh/vtc/port"
)

func coverageTree(t *testing.T) string {
	t.Helper()
	root := reachTree(t)
	for _, name := range []string{"src/other.ts", "src/new.ts"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte("export {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func recorded() map[string][]string {
	return map[string][]string{
		"tests/a.spec.ts":     {"src/app.ts", "src/other.ts"},
		"tests/b.spec.ts":     {"src/other.ts"},
		"tests/c.spec.ts":     {"src/app.ts"},
		"tests/setup.spec.ts": {"src/setup.ts"},
	}
}

func reachedBy(t *testing.T, root string, specs map[string][]string, since []string, changed ...string) playwright.Reach {
	t.Helper()
	pw, err := playwright.New(reachRunner{root: root})
	if err != nil {
		t.Fatal(err)
	}
	abs := make([]string, len(changed))
	for i, c := range changed {
		abs[i] = filepath.Join(root, filepath.FromSlash(c))
	}
	cov := &playwright.Coverage{Map: cover.Map{Commit: "m", Specs: specs}, Root: root, Changed: since}
	r, err := pw.ReachedBy(context.Background(), root, nil, "base", abs, playwright.Graph{CacheDir: t.TempDir()}, cov)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestReachedByCoverageSelectsTheSpecsThatExercisedAChangedApplicationFile(t *testing.T) {
	root := coverageTree(t)
	r := reachedBy(t, root, recorded(), []string{"src/app.ts"}, "src/app.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "c.spec.ts"}) {
		t.Fatalf("got %+v, want a and c", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAFileNoSpecExercised(t *testing.T) {
	root := coverageTree(t)
	r := reachedBy(t, root, recorded(), []string{"src/new.ts"}, "src/new.ts")
	if !r.All || !strings.Contains(r.Reason, "no recorded spec exercised src/new.ts") || len(r.Listing.Tests) != 4 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForADeletedOrRenamedFile(t *testing.T) {
	root := coverageTree(t)
	specs := recorded()
	specs["tests/a.spec.ts"] = append(specs["tests/a.spec.ts"], "src/gone.ts")
	r := reachedBy(t, root, specs, []string{"src/gone.ts", "src/renamed.ts"}, "src/gone.ts")
	if !r.All || !strings.Contains(r.Reason, "is gone") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageSelectsASpecItHasNoCleanRecordOf(t *testing.T) {
	root := coverageTree(t)
	specs := recorded()
	delete(specs, "tests/c.spec.ts")
	r := reachedBy(t, root, specs, []string{"src/other.ts"}, "src/other.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts", "c.spec.ts"}) {
		t.Fatalf("got %+v, want the two that exercised it and the unrecorded one", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAnApplicationFileChangedBeforeTheMap(t *testing.T) {
	root := coverageTree(t)
	r := reachedBy(t, root, recorded(), nil, "src/app.ts")
	if !r.All || !strings.Contains(r.Reason, "src/app.ts changed since the base but not since the coverage map") || len(r.Listing.Tests) != 4 {
		t.Fatalf("a changed file the map cannot account for must run everything: %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestWhenOnlyOneOfTwoChangedFilesIsInTheMapWindow(t *testing.T) {
	root := coverageTree(t)
	r := reachedBy(t, root, recorded(), []string{"src/other.ts"}, "src/app.ts", "src/other.ts")
	if !r.All || !strings.Contains(r.Reason, "src/app.ts") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestWhenTheConfigChangedSinceTheMap(t *testing.T) {
	root := coverageTree(t)
	r := reachedBy(t, root, recorded(), []string{"playwright.config.ts"})
	if !r.All || !strings.Contains(r.Reason, "config") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageStillFollowsImportsOfTestFiles(t *testing.T) {
	root := coverageTree(t)
	r := reachedBy(t, root, recorded(), []string{"tests/helpers/login.ts"}, "tests/helpers/login.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts"}) {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageFollowsAnApplicationFileASpecImports(t *testing.T) {
	root := coverageTree(t)
	body := "import { app } from '../src/app'\nimport { login } from './helpers/login'\n"
	if err := os.WriteFile(filepath.Join(root, "tests", "b.spec.ts"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	r := reachedBy(t, root, recorded(), []string{"src/app.ts"}, "src/app.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts", "c.spec.ts"}) {
		t.Fatalf("got %+v, want b through its import besides a and c through coverage", r)
	}
}

func TestReachedByCoverageAddsTheSpecsThatLoadedAScriptInsideTheTestDirectory(t *testing.T) {
	root := coverageTree(t)
	specs := recorded()
	specs["tests/c.spec.ts"] = append(specs["tests/c.spec.ts"], "tests/helpers/login.ts")
	r := reachedBy(t, root, specs, []string{"tests/helpers/login.ts"}, "tests/helpers/login.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts", "c.spec.ts"}) {
		t.Fatalf("got %+v, want the importers a and b besides c, which loaded it in the browser", r)
	}
}

type changesRepo struct {
	port.Repo
	base string
}

func (r changesRepo) Changes(context.Context, string, string) (port.Changes, error) {
	return port.Changes{Base: r.base, Files: []string{"src/app.ts", ".shinsoku/x"}}, nil
}

func TestOpenCoverageAcceptsAMapMadeOnAnAbbreviatedCommit(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, ".shinsoku")
	m := cover.Map{Step: "e2e", Commit: "8f42132", Facts: "f", Specs: map[string][]string{"tests/a.spec.ts": {"src/app.ts"}}}
	if err := cover.Write(cover.Path(state, "e2e"), m); err != nil {
		t.Fatal(err)
	}
	cov, why := playwright.OpenCoverage(context.Background(), changesRepo{base: "8f4213298b09753bac56f469a2c6bda1017e3feb"}, root, state, "e2e", "f", playwright.ServedBuild{})
	if cov == nil || !slices.Equal(cov.Changed, []string{"src/app.ts"}) {
		t.Fatalf("got %+v, %q", cov, why)
	}
	cov, why = playwright.OpenCoverage(context.Background(), changesRepo{base: "aaaaaaaaaaaa"}, root, state, "e2e", "f", playwright.ServedBuild{})
	if cov != nil || !strings.Contains(why, "does not descend") {
		t.Fatalf("got %+v, %q", cov, why)
	}
}

func TestReachedByCoverageAlwaysSelectsASkippedTestOfASpecItDidNotSelect(t *testing.T) {
	root := coverageTree(t)
	pw, err := playwright.New(reachRunner{root: root})
	if err != nil {
		t.Fatal(err)
	}
	m := cover.Map{Commit: "m", Specs: recorded(), Skips: map[string][]string{"tests/b.spec.ts": {"chromium › b.spec.ts:3 › works"}}}
	cov := &playwright.Coverage{Map: m, Root: root, Changed: []string{"src/app.ts"}}
	r, err := pw.ReachedBy(context.Background(), root, nil, "base", []string{filepath.Join(root, "src/app.ts")}, playwright.Graph{CacheDir: t.TempDir()}, cov)
	if err != nil {
		t.Fatal(err)
	}
	got := files(r)
	if r.All || !slices.Contains(got, "b.spec.ts") || !strings.Contains(r.Why[filepath.Join(r.Listing.Root, "b.spec.ts")], "skipped") {
		t.Fatalf("got %v %+v", got, r.Why)
	}
}

func TestAnEditSequenceSelectsOnlyTheLastEditOnceTheEarlierOnesAreRecorded(t *testing.T) {
	root := coverageTree(t)
	stale := reachedBy(t, root, recorded(), []string{"src/other.ts", "src/app.ts"}, "src/app.ts")
	if !slices.Equal(files(stale), []string{"a.spec.ts", "b.spec.ts", "c.spec.ts"}) {
		t.Fatalf("without a refresh the earlier edit of other.ts still reaches b: %v", files(stale))
	}
	rerecorded := cover.Map{Commit: "c2", Specs: recorded()}.Merge(nil, nil, cover.Map{Commit: "c2", Specs: recorded()})
	fresh := reachedBy(t, root, rerecorded.Specs, []string{"src/app.ts"}, "src/app.ts")
	if !slices.Equal(files(fresh), []string{"a.spec.ts", "c.spec.ts"}) {
		t.Fatalf("with the earlier edit recorded only the specs that exercised app.ts run: %v", files(fresh))
	}
}

func writeServed(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	writeBuild(t, dir, files)
}

func TestOpenCoverageJudgesTheServedBuildAgainstTheOneTheMapWasRecordedOn(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, ".shinsoku")
	dist := filepath.Join(root, "dist")
	writeServed(t, dist, map[string]string{"index.html": `<script src="/assets/main-AbCd1234.js">`, "assets/main-AbCd1234.js": "run()", "esm/lib.js": "lib()"})
	snap, err := cover.ReadBuild(dist, "dist")
	if err != nil {
		t.Fatal(err)
	}
	m := cover.Map{Step: "e2e", Commit: "8f42132", Facts: "f", Specs: map[string][]string{"tests/a.spec.ts": {"src/app.ts"}}, Build: &snap.Build,
		Loads: map[string][]string{"tests/a.spec.ts": {"assets/main.js"}}}
	if err := cover.Write(cover.Path(state, "e2e"), m); err != nil {
		t.Fatal(err)
	}
	repo := changesRepo{base: "8f4213298b09753bac56f469a2c6bda1017e3feb"}
	open := func(declared string) *playwright.BuildState {
		cov, why := playwright.OpenCoverage(context.Background(), repo, root, state, "e2e", "f", playwright.ServedBuild{Dir: declared, Path: dist})
		if cov == nil {
			t.Fatalf("not usable: %s", why)
		}
		return cov.Build
	}
	if got := open("dist"); got == nil || !got.Same {
		t.Fatalf("the same build: %+v", got)
	}
	writeServed(t, dist, map[string]string{"index.html": `<script src="/assets/main-WxYz5678.js">`, "assets/main-WxYz5678.js": "run()", "esm/lib.js": "lib()"})
	if got := open("dist"); got == nil || !got.Same {
		t.Fatalf("a rebuild that only renamed the hash: %+v", got)
	}
	writeServed(t, dist, map[string]string{"index.html": `<script src="/assets/main-WxYz5678.js">`, "assets/main-WxYz5678.js": "run()", "esm/lib.js": "lib(2)"})
	if got := open("dist"); got == nil || got.Same || !got.Scripts || !slices.Equal(got.Changed, []string{"esm/lib.js"}) {
		t.Fatalf("one script differs: %+v", got)
	}
	writeServed(t, dist, map[string]string{"index.html": `<script src="/assets/main-WxYz5678.js"><p>`, "assets/main-WxYz5678.js": "run()", "esm/lib.js": "lib()"})
	if got := open("dist"); got == nil || got.Same || got.Scripts || !strings.Contains(got.Why, "index.html") {
		t.Fatalf("a document differs: %+v", got)
	}
	if got := open("out"); got == nil || got.Same || !strings.Contains(got.Why, "not the one") {
		t.Fatalf("another directory: %+v", got)
	}
	if err := os.RemoveAll(dist); err != nil {
		t.Fatal(err)
	}
	if got := open("dist"); got == nil || got.Same || !strings.Contains(got.Why, "does not exist") {
		t.Fatalf("no build: %+v", got)
	}
}
