package app_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/flaky"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/ci"
)

type countingReads struct {
	port.Splitter
	reads *int
}

func (c countingReads) Read(results io.Reader, log io.Writer) (port.ShardResults, error) {
	*c.reads++
	return c.Splitter.Read(results, log)
}

func TestHistoryReadsTheResultsOfTheShownRunsOnly(t *testing.T) {
	env := inspectProject(t)
	var reads int
	env.Registry.Splitters["gotest"] = countingReads{Splitter: env.Registry.Splitters["gotest"], reads: &reads}
	r := cli(t, env, "history", "-n", "1")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "c3d4e5f+") {
		t.Fatalf("history -n 1: %d\n%s", r.code, r.stdout)
	}
	if reads != 1 {
		t.Fatalf("history -n 1 read the results of %d split steps, want only the shown run's 1", reads)
	}
}

func writeShard(t *testing.T, dir string, rec ci.Record) {
	t.Helper()
	data, err := rec.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	shard := filepath.Join(dir, ".shinsoku", "shards", "0")
	if err := os.MkdirAll(shard, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(shard, ci.RecordFile)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	when := inspectNow.Add(-time.Hour)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

func shardHistory(t *testing.T, dir string) string {
	t.Helper()
	env := newEnv(t, dir, "NO_COLOR=1")
	env.Now = func() time.Time { return inspectNow }
	r := cli(t, env, "history")
	if r.code != app.ExitOK {
		t.Fatalf("history: %d %s", r.code, r.stderr)
	}
	return r.stdout
}

func TestHistoryShowsAShardAcceptedByFlakyPassAsPassed(t *testing.T) {
	dir := setup(t)
	plan, err := ci.Build(ci.Input{Task: "unit", Identity: ci.Identity{Commit: "feedfacecafe"}, Packages: []string{"p/a"},
		Declared: map[string]ci.Declared{"p/a": {Tests: []string{"TestA", "TestB"}}}, Shards: 1})
	if err != nil {
		t.Fatal(err)
	}
	data, err := plan.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".shinsoku"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".shinsoku", "plan.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := ci.Record{Schema: ci.Schema, Plan: ci.ID(data), Task: "unit", Shard: 0, Of: 1, Identity: plan.Identity, WallMS: 1000,
		Packages: []ci.Result{{Name: "p/a", Result: "fail"}},
		Tests:    map[string][]ci.Result{"p/a": {{Name: "TestA", Result: "pass"}, {Name: "TestB", Result: "fail"}}},
		Failed:   []string{"p/a.TestB"}, FlakyPass: true,
		Flaky: &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "p/a", Name: "TestB", Label: flaky.LabelFlaky}}}}
	if ok, why := ci.Accepted(plan, rec); !ok {
		t.Fatalf("fixture not accepted: %s", why)
	}
	writeShard(t, dir, rec)
	if out := shardHistory(t, dir); !strings.Contains(out, "passed by flaky-pass") {
		t.Fatalf("a shard accepted by --flaky-pass:\n%s", out)
	}
	if err := os.Remove(filepath.Join(dir, ".shinsoku", "plan.json")); err != nil {
		t.Fatal(err)
	}
	if out := shardHistory(t, dir); !strings.Contains(out, "flaky-pass unchecked") {
		t.Fatalf("a --flaky-pass shard whose plan is gone:\n%s", out)
	}
}

func TestHistoryCountsFailedTestsNotFailedPackages(t *testing.T) {
	dir := setup(t)
	writeShard(t, dir, ci.Record{Schema: ci.Schema, Task: "unit", Shard: 0, Of: 1, Identity: ci.Identity{Commit: "feedfacecafe"}, WallMS: 1000,
		Packages: []ci.Result{{Name: "p/a", Result: "fail"}, {Name: "p/b", Result: "fail"}},
		Tests:    map[string][]ci.Result{"p/a": {{Name: "TestA", Result: "pass"}, {Name: "TestB", Result: "fail"}}},
		Failed:   []string{"p/a", "p/a.TestB", "p/b"}})
	out := shardHistory(t, dir)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "FAILED TESTS") || !strings.HasSuffix(lines[1], " 2             1") {
		t.Fatalf("one failed test among two failed packages:\n%s", out)
	}
}

func TestVersionLabelsTheCommitTimeApartFromTheBuildTime(t *testing.T) {
	env := inspectProject(t)
	env.Build = &app.BuildInfo{Version: "1.2.3", Commit: "0123456789ab", Date: "unknown", CommitTime: "2026-12-01T10:00:00Z", Go: "go1.27.3", Platform: "linux/amd64"}
	want := "shinsoku 1.2.3\ncommit    0123456789ab\ncommitted 2026-12-01T10:00:00Z\nbuilt     unknown\ngo        go1.27.3\nplatform  linux/amd64\n"
	if r := cli(t, env, "version"); r.code != app.ExitOK || r.stdout != want {
		t.Fatalf("version:\n%s", r.stdout)
	}
}
