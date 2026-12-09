package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/runrec"
)

const recordSecret = "rec0rd-s3cret-value"

func runRecords(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, ".shinsoku", "runs", "*", runrec.File))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(filepath.Dir(p))] = data
	}
	return out
}

func TestEveryRunWritesARunRecordWithoutCommandsOrEnvironment(t *testing.T) {
	dir := t.TempDir()
	config := "version: 1\ngates:\n  check:\n    steps:\n      - id: ok\n        run: echo ok\n        env: {API_TOKEN: " + recordSecret + "}\n" +
		"      - id: bad\n        run: test x = " + recordSecret + "\n"
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir, "SECRET_TOKEN="+recordSecret)
	if r := cli(t, env, "run"); r.code != app.ExitFail {
		t.Fatalf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	records := runRecords(t, dir)
	if len(records) != 1 {
		t.Fatalf("%d run records, want 1", len(records))
	}
	for name, data := range records {
		if strings.Contains(string(data), recordSecret) {
			t.Fatalf("%s holds a command or an environment value:\n%s", name, data)
		}
		var rec runrec.Record
		if err := json.Unmarshal(data, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.OS != runtime.GOOS || rec.Arch != runtime.GOARCH {
			t.Fatalf("platform %s/%s", rec.OS, rec.Arch)
		}
		if rec.Schema != runrec.Schema || rec.ID != name || rec.Kind != runrec.KindRun || rec.Status != "failed" || len(rec.Steps) != 2 || rec.End.Before(rec.Start) {
			t.Fatalf("record %+v", rec)
		}
		if _, err := os.Stat(filepath.Join(dir, ".shinsoku", "runs", name, "report.json")); err != nil {
			t.Fatalf("the record is not beside its report: %v", err)
		}
	}
}

func TestRunRecordsAreCappedAndCanBeTurnedOff(t *testing.T) {
	dir := setup(t)
	off := newEnv(t, dir, "VTC_RUN_RECORDS=0")
	if r := cli(t, off, "run"); r.code != app.ExitOK {
		t.Fatalf("%s%s", r.stdout, r.stderr)
	}
	if n := len(runRecords(t, dir)); n != 0 {
		t.Fatalf("VTC_RUN_RECORDS=0 wrote %d records", n)
	}
	capped := newEnv(t, dir, "VTC_RUN_RECORDS=1")
	for range 2 {
		if r := cli(t, capped, "run"); r.code != app.ExitOK {
			t.Fatalf("%s%s", r.stdout, r.stderr)
		}
	}
	if n := len(runRecords(t, dir)); n != 1 {
		t.Fatalf("VTC_RUN_RECORDS=1 kept %d records", n)
	}
	entries, err := os.ReadDir(filepath.Join(dir, ".shinsoku", "runs"))
	if err != nil || len(entries) != 3 {
		t.Fatalf("pruning records removed run folders: %v %v", entries, err)
	}
}

func TestACIShardWritesARunRecordWithItsFlakyLabelsAndUsage(t *testing.T) {
	dir := skewRepo(t, flakyProject, flakyFiles)
	mark := filepath.Join(t.TempDir(), "mark")
	env := newEnv(t, dir, "SKEW_MARK="+mark, "SKEW_TOKEN="+recordSecret)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	mustCLI(t, env, app.ExitFail, "test", "--shard", "0", "--flaky", "2")
	records := runRecords(t, dir)
	if len(records) != 1 {
		t.Fatalf("%d run records, want 1", len(records))
	}
	for name, data := range records {
		if strings.Contains(string(data), recordSecret) {
			t.Fatalf("%s holds an environment value:\n%s", name, data)
		}
		var rec runrec.Record
		if err := json.Unmarshal(data, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Kind != runrec.KindShard || rec.Task != "test" || rec.Shard == nil || rec.Shard.Of != 1 || rec.Status != "failed" || len(rec.Git.Commit) < 40 {
			t.Fatalf("record %+v", rec)
		}
		if len(rec.Steps) != 1 || (runtime.GOOS == "linux" && (rec.Steps[0].CPUMS <= 0 || rec.Steps[0].PeakRSSKiB <= 0)) {
			t.Fatalf("shard step %+v: want its CPU and peak memory", rec.Steps)
		}
		if len(rec.Flaky) != 1 || rec.Flaky[0].Name != "example.com/skew/slow.TestOnceThenPasses" || rec.Flaky[0].Label == "" {
			t.Fatalf("flaky %+v", rec.Flaky)
		}
	}
}

func TestAShardPassesWhenItsRunRecordCannotBeWritten(t *testing.T) {
	dir := skewRepo(t, flakyProject, flakyFiles)
	mark := filepath.Join(t.TempDir(), "mark")
	if err := os.WriteFile(mark, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir, "SKEW_MARK="+mark)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	if err := os.RemoveAll(filepath.Join(dir, ".shinsoku", "runs")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".shinsoku", "runs"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := mustCLI(t, env, app.ExitOK, "test", "--shard", "0")
	if !strings.Contains(r.stderr, "warning") || !strings.HasPrefix(r.stdout, "shard 0 of 1: PASS") {
		t.Fatalf("stdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
}
