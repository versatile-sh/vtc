package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCIFailingShardReportsFailInItsSummaryAndItsJUnit(t *testing.T) {
	dir := skewRepo(t, flakyProject, flakyFiles)
	env := newEnv(t, dir, "SKEW_MARK="+filepath.Join(t.TempDir(), "mark"), "SKEW_BROKEN=1")
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	out := t.TempDir()
	junitPath, summaryPath := filepath.Join(out, "shard.xml"), filepath.Join(out, "shard.md")
	mustCLI(t, env, app.ExitFail, "test", "--shard", "0", "--junit", junitPath, "--summary", summaryPath)
	x, md := readText(t, junitPath), readText(t, summaryPath)
	if !strings.Contains(x, "<failure ") || !strings.Contains(md, "**FAIL**") || !strings.Contains(md, "TestBrokenWhenAsked") {
		t.Fatalf("JUnit:\n%s\nsummary:\n%s", x, md)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 2 {
		t.Fatalf("the report directory holds %v, %v: a temporary file was left behind", entries, err)
	}
}

func TestCIFlakyPassShardJUnitAndSummaryAgree(t *testing.T) {
	dir := skewRepo(t, flakyProject, flakyFiles)
	env := newEnv(t, dir, "SKEW_MARK="+filepath.Join(t.TempDir(), "mark"))
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	out := t.TempDir()
	junitPath, summaryPath := filepath.Join(out, "shard.xml"), filepath.Join(out, "shard.md")
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--flaky", "2", "--flaky-pass", "--junit", junitPath, "--summary", summaryPath)
	x, md := readText(t, junitPath), readText(t, summaryPath)
	if strings.Contains(x, "<failure ") || !strings.Contains(x, "<flakyFailure ") || !strings.Contains(x, `failures="0"`) {
		t.Fatalf("JUnit of an accepted shard:\n%s", x)
	}
	if !strings.Contains(md, "**PASS by --flaky-pass") || !strings.Contains(md, "0 failed") || !strings.Contains(md, "1 flaky") {
		t.Fatalf("summary of an accepted shard:\n%s", md)
	}
}

func TestCIReportWriteErrorNeverMasksTheShardsOwnVerdict(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(blocker, "shard.xml")

	failing := newEnv(t, skewRepo(t, flakyProject, flakyFiles), "SKEW_MARK="+filepath.Join(t.TempDir(), "mark"), "SKEW_BROKEN=1")
	mustCLI(t, failing, app.ExitOK, "plan", "test", "--shards", "1")
	r := mustCLI(t, failing, app.ExitFail, "test", "--shard", "0", "--junit", bad)
	if !strings.Contains(r.stdout, "shard 0 of 1: FAIL") || !strings.Contains(r.stdout, "fail     ") || !strings.Contains(r.stdout, "log      ") {
		t.Fatalf("a failing shard lost its output:\n%s", r.stdout)
	}
	if !strings.Contains(r.stderr, "report") || !strings.Contains(r.stderr, blocker) {
		t.Fatalf("the write error was not reported:\n%s", r.stderr)
	}

	passing := newEnv(t, skewRepo(t, flakyProject, flakyFiles), "SKEW_MARK="+filepath.Join(t.TempDir(), "mark"))
	mustCLI(t, passing, app.ExitOK, "plan", "test", "--shards", "1")
	r = mustCLI(t, passing, app.ExitUsage, "test", "--shard", "0", "--flaky", "2", "--flaky-pass", "--junit", bad)
	if !strings.Contains(r.stdout, "PASS by --flaky-pass") || !strings.Contains(r.stderr, blocker) {
		t.Fatalf("a passing shard with an unwritable report:\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
}

func TestCIRefusedShardStillWritesAFailReport(t *testing.T) {
	dir := skewRepo(t, skewProject, skewFiles)
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	yml := filepath.Join(dir, "shinsoku.yml")
	changed := strings.ReplaceAll(skewProject, "-count=1 -covermode=set", "-count=1 -covermode=set -short")
	if err := os.WriteFile(yml, []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	junitPath, summaryPath := filepath.Join(out, "shard.xml"), filepath.Join(out, "shard.md")
	r := mustCLI(t, env, app.ExitUsage, "test", "--shard", "0", "--out", t.TempDir(), "--junit", junitPath, "--summary", summaryPath)
	if !strings.Contains(r.stderr, "shard 0 refused") {
		t.Fatalf("stderr:\n%s", r.stderr)
	}
	x, md := readText(t, junitPath), readText(t, summaryPath)
	if !strings.Contains(x, `errors="1"`) || !strings.Contains(x, "shard 0 refused") || !strings.Contains(md, "**FAIL") || !strings.Contains(md, "shard 0 of 2") {
		t.Fatalf("JUnit:\n%s\nsummary:\n%s", x, md)
	}
}

func TestCIReportAtTheProjectRootDoesNotChangeTheTreeHashLaterShardsCompare(t *testing.T) {
	dir := skewRepo(t, skewProject, skewFiles)
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--junit", "junit.xml", "--summary", "summary.md")
	for _, name := range []string{"junit.xml", "summary.md"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("the report %s was not written: %v", name, err)
		}
	}
	mustCLI(t, env, app.ExitOK, "test", "--shard", "1", "--junit", "junit.xml", "--summary", "summary.md")
}

func TestCIStaleReportAtThePlanRootNeverMakesAShardRefuse(t *testing.T) {
	dir := skewRepo(t, skewProject, skewFiles)
	env := newEnv(t, dir)
	flags := []string{"--junit", "junit.xml", "--summary", "summary.md"}
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	mustCLI(t, env, app.ExitOK, append([]string{"test", "--shard", "0"}, flags...)...)

	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	for _, shard := range []string{"0", "1"} {
		mustCLI(t, env, app.ExitOK, append([]string{"test", "--shard", shard}, flags...)...)
	}
	mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, ciShardDirs(2)...)...)

	extra := filepath.Join(dir, "fast1", "extra.go")
	if err := os.WriteFile(extra, []byte("package fast1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := mustCLI(t, env, app.ExitUsage, append([]string{"test", "--shard", "0"}, flags...)...)
	if !strings.Contains(r.stderr, "tree:") {
		t.Fatalf("a file the plan never saw must still be refused:\n%s", r.stderr)
	}
}

func TestCIChangedPlannedUntrackedFileStillRefuses(t *testing.T) {
	dir := skewRepo(t, skewProject, skewFiles)
	env := newEnv(t, dir)
	notes := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notes, []byte("at plan time\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--junit", "junit.xml")
	if err := os.WriteFile(notes, []byte("changed after the plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := mustCLI(t, env, app.ExitUsage, "test", "--shard", "1", "--junit", "junit.xml")
	if !strings.Contains(r.stderr, "tree:") {
		t.Fatalf("a planned untracked file that changed must still refuse:\n%s", r.stderr)
	}
}

func TestCIPlanWithoutBaseKeepsTheStrictTreeComparison(t *testing.T) {
	dir := skewRepo(t, skewProject, skewFiles)
	env := newEnv(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "junit.xml"), []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	planPath := filepath.Join(dir, ".shinsoku", "plan.json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(readText(t, planPath)), &doc); err != nil {
		t.Fatal(err)
	}
	identity := doc["identity"].(map[string]any)
	if identity["base"] == nil || identity["untracked"] == nil {
		t.Fatalf("the plan did not record its untracked files: %v", identity)
	}
	delete(identity, "base")
	delete(identity, "untracked")
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	r := mustCLI(t, env, app.ExitUsage, "test", "--shard", "0", "--junit", "junit.xml")
	if !strings.Contains(r.stderr, "tree:") {
		t.Fatalf("an old plan must compare the whole tree:\n%s", r.stderr)
	}
	if err := os.WriteFile(filepath.Join(dir, "junit.xml"), []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0")
}
