package app

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/gitrepo"
	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
	playwrightsplit "github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

type coverRepo struct {
	gitrepo.Repo
	heads []string
	files []string
}

func (r *coverRepo) Head(context.Context, string) (schema.Git, bool) {
	head := r.heads[0]
	if len(r.heads) > 1 {
		r.heads = r.heads[1:]
	}
	return schema.Git{Head: head}, true
}

func (r *coverRepo) Changes(context.Context, string, string) (port.Changes, error) {
	return port.Changes{Base: "HEAD", Files: r.files}, nil
}

type nodeRunner struct{}

func (nodeRunner) Run(_ context.Context, _, name string, _ ...string) ([]byte, error) {
	if name == "node" {
		return []byte("v22.1.0 x64\n"), nil
	}
	return nil, os.ErrNotExist
}

func coverEnv(t *testing.T, repo port.Repo) (Env, string) {
	t.Helper()
	dir := t.TempDir()
	pkg := filepath.Join(dir, "node_modules", "@playwright", "test")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"version":"1.56.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := Registry{Repo: repo, Splitters: map[string]port.Splitter{playwrightsplit.Name: playwrightsplit.Splitter{Runner: nodeRunner{}}}}
	return Env{Dir: dir, Registry: reg}, dir
}

func writeCoverRaw(t *testing.T, dir string, spec string, partial bool, sources ...string) string {
	t.Helper()
	raw := filepath.Join(dir, "results.json"+playwrightsplit.RawSuffix)
	if err := os.MkdirAll(raw, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := map[string]any{"spec": filepath.Join(dir, spec), "partial": partial, "scripts": []any{map[string]any{"url": "http://app.test/main.js", "sources": sources}}}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raw, spec+".json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return raw
}

func coverStep() port.Step {
	return port.Step{ID: "e2e", Run: []string{"npx playwright test"}, Split: &port.Split{By: playwrightsplit.Name, Shards: 1},
		Select: &port.Select{By: playwrightsplit.CoverageName}}
}

func TestACleanFullRunRecordsTheSourcesOfTheSpecsThatPassed(t *testing.T) {
	repo := &coverRepo{heads: []string{"c1"}, files: []string{"notes.md", ".shinsoku/x"}}
	env, dir := coverEnv(t, repo)
	c := newCollector(env)
	c.watching(t.Context(), "e2e", port.SplitRequest{Step: coverStep()}, port.SplitPlan{Units: port.Units{All: []string{"a#1", "b#1"}}})
	raw := writeCoverRaw(t, dir, "a.spec.ts", false, fileURL(dir, "src/a.ts"))
	writeCoverRaw(t, dir, "b.spec.ts", false, fileURL(dir, "src/b.ts"))
	c.mu.Lock()
	c.cover["e2e"].raws = []string{raw}
	c.mu.Unlock()
	results := map[string]port.ShardResults{"e2e#01": {Tests: []port.TestResult{
		{Name: "a#1", Result: "passed", Package: "a.spec.ts"}, {Name: "b#1", Result: "failed", Package: "b.spec.ts"},
	}}}
	var live strings.Builder
	c.learn(t.Context(), &live, "e2e", results)
	m, ok, err := cover.Read(cover.Path(filepath.Join(dir, stateDir), "e2e"))
	if err != nil || !ok {
		t.Fatalf("no map: %v, %v; %s", ok, err, live.String())
	}
	if m.Commit != "c1" || len(m.Dirty) != 1 || m.Dirty[0] != "notes.md" || len(m.Specs) != 1 || m.Specs["a.spec.ts"][0] != "src/a.ts" {
		t.Fatalf("map %+v: only the passing spec is recorded, with the commit and the file already changed", m)
	}
}

func TestASkippedTestDoesNotKeepItsSpecOutOfTheMapAndIsRecordedWithIt(t *testing.T) {
	repo := &coverRepo{heads: []string{"c1"}}
	env, dir := coverEnv(t, repo)
	c := newCollector(env)
	c.watching(t.Context(), "e2e", port.SplitRequest{Step: coverStep()}, port.SplitPlan{Units: port.Units{All: []string{"a#1", "a#2", "b#1"}}})
	raw := writeCoverRaw(t, dir, "a.spec.ts", false, fileURL(dir, "src/a.ts"))
	writeCoverRaw(t, dir, "b.spec.ts", true, fileURL(dir, "src/b.ts"))
	c.mu.Lock()
	c.cover["e2e"].raws = []string{raw}
	c.mu.Unlock()
	results := map[string]port.ShardResults{"e2e#01": {Tests: []port.TestResult{
		{Name: "a#1", Result: "passed", Package: "a.spec.ts"}, {Name: "a#2", Result: "skipped", Package: "a.spec.ts"}, {Name: "b#1", Result: "passed", Package: "b.spec.ts"},
	}}}
	var live strings.Builder
	c.learn(t.Context(), &live, "e2e", results)
	m, ok, err := cover.Read(cover.Path(filepath.Join(dir, stateDir), "e2e"))
	if err != nil || !ok {
		t.Fatalf("no map: %v, %v; %s", ok, err, live.String())
	}
	if len(m.Specs) != 1 || len(m.Skips["a.spec.ts"]) != 1 || m.Skips["a.spec.ts"][0] != "a#2" {
		t.Fatalf("map %+v: a spec with a skipped test is recorded with it", m)
	}
	if !strings.Contains(live.String(), "no clean record: b.spec.ts: partial record") {
		t.Fatalf("the spec left out says why: %s", live.String())
	}
}

func TestACoverageRunIsNotRecordedWhenATestHasNoResultOrTheTreeMoved(t *testing.T) {
	repo := &coverRepo{heads: []string{"c1", "c2"}}
	env, dir := coverEnv(t, repo)
	c := newCollector(env)
	c.watching(t.Context(), "e2e", port.SplitRequest{Step: coverStep()}, port.SplitPlan{Units: port.Units{All: []string{"a#1"}}})
	raw := writeCoverRaw(t, dir, "a.spec.ts", false, fileURL(dir, "src/a.ts"))
	c.mu.Lock()
	w := c.cover["e2e"]
	w.raws = []string{raw}
	c.mu.Unlock()
	ok := map[string]port.ShardResults{"e2e#01": {Tests: []port.TestResult{{Name: "a#1", Result: "passed", Package: "a.spec.ts"}}}}
	if why := c.store(t.Context(), w, map[string]port.ShardResults{}); !strings.Contains(why, "no result") {
		t.Fatalf("a planned test with no result: %q", why)
	}
	if why := c.store(t.Context(), w, ok); !strings.Contains(why, "tree changed") {
		t.Fatalf("the head moved while the suite ran: %q", why)
	}
	if _, found, _ := cover.Read(cover.Path(filepath.Join(dir, stateDir), "e2e")); found {
		t.Fatal("nothing may be recorded")
	}
}

func TestASelectedRunWatchesForCoverageAndAPlainSelectorDoesNot(t *testing.T) {
	env, _ := coverEnv(t, &coverRepo{heads: []string{"c1"}})
	c := newCollector(env)
	c.watching(t.Context(), "e2e", port.SplitRequest{Step: coverStep(), Only: []string{"a#1"}}, port.SplitPlan{})
	if w := c.cover["e2e"]; w == nil || !w.narrowed {
		t.Fatalf("a selected run must watch and know it is narrowed: %v", c.cover)
	}
	delete(c.cover, "e2e")
	plain := coverStep()
	plain.Select.By = "playwright"
	c.watching(t.Context(), "e2e", port.SplitRequest{Step: plain}, port.SplitPlan{})
	if len(c.cover) != 0 {
		t.Fatalf("watching %v", c.cover)
	}
}

func fileURL(dir, name string) string {
	p := filepath.ToSlash(filepath.Join(dir, name))
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func TestWholeOfCountsASpecWholeOnlyWhenEveryListedTestRan(t *testing.T) {
	tests := map[string][]string{"a.spec.ts": {"a#1", "a#2"}, "b.spec.ts": {"b#1"}, "gone.spec.ts": {"g#1"}}
	listed := map[string][]string{"a.spec.ts": {"a#1", "a#2"}, "b.spec.ts": {"b#1", "b#2", "b#3"}}
	got := wholeOf(tests, listed)
	if !got["a.spec.ts"] || got["b.spec.ts"] || got["gone.spec.ts"] {
		t.Fatalf("a ran in full, b only in part, and a spec the listing no longer holds is never whole: %v", got)
	}
}

func TestRanInFullNamesTheRecordedSpecsThatRanWhole(t *testing.T) {
	dir := t.TempDir()
	recorded := map[string][]string{"tests/a.spec.ts": nil, "tests/b.spec.ts": nil, "tests/c.spec.ts": nil}
	outcome := map[string]bool{"tests/a.spec.ts": true, "tests/b.spec.ts": true}
	whole := map[string]bool{"tests/a.spec.ts": true, "tests/b.spec.ts": false}
	got := ranInFull(recorded, dir, outcome, whole)
	if len(got) != 1 || !got["tests/a.spec.ts"] {
		t.Fatalf("only a ran in full: b ran in part and c did not run: %v", got)
	}
}

func TestWholeOfCountsTheDuplicateResultsOfOneTestOnce(t *testing.T) {
	tests := map[string][]string{"a.spec.ts": {"a#1", "a#1", "a#1"}, "b.spec.ts": {"b#1", "b#2", "b#2"}}
	listed := map[string][]string{"a.spec.ts": {"a#1", "a#2"}, "b.spec.ts": {"b#1", "b#2"}}
	got := wholeOf(tests, listed)
	if got["a.spec.ts"] || !got["b.spec.ts"] {
		t.Fatalf("a ran one of its two tests three times and is not whole; b ran both: %v", got)
	}
}

func TestWholeOfIgnoresAResultTheListingDoesNotHold(t *testing.T) {
	tests := map[string][]string{"a.spec.ts": {"a#1", "a#unlisted"}}
	listed := map[string][]string{"a.spec.ts": {"a#1", "a#2"}}
	if got := wholeOf(tests, listed); got["a.spec.ts"] {
		t.Fatalf("an unlisted result cannot stand in for the listed test a#2 that never ran: %v", got)
	}
}
