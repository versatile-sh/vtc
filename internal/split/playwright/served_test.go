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
