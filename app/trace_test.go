package app_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/trace"
)

func TestTraceRecordsEveryPhaseAndEveryStepSpawn(t *testing.T) {
	dir := setup(t)
	commitAll(t, dir, "out/\n.shinsoku/\n")
	env := newEnv(t, dir)
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	r := cli(t, env, "--trace", path, "run")
	if r.code != app.ExitOK {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, "trace    "+path) {
		t.Fatalf("no end-of-run trace summary on stderr:\n%s", r.stderr)
	}
	phases := map[string]bool{}
	stepSpans := map[float64]string{}
	spawnsPerStep := map[string]int{}
	var runs []map[string]any
	recs := traceRecords(t, path)
	for _, rec := range recs {
		if rec["kind"] == "span" {
			phases[rec["phase"].(string)] = true
			if rec["phase"] == "step" {
				stepSpans[rec["id"].(float64)] = rec["name"].(string)
			}
		}
		if rec["kind"] == "run" {
			runs = append(runs, rec)
		}
	}
	for _, rec := range recs {
		if rec["kind"] != "spawn" {
			continue
		}
		if id, ok := stepSpans[rec["parent"].(float64)]; ok {
			spawnsPerStep[id]++
		}
	}
	for _, want := range []string{"config", "validate", "select", "execute", "inputs", "isolation", "schedule", "step", "report", "record"} {
		if !phases[want] {
			t.Errorf("no %q span; phases %v", want, phases)
		}
	}
	want := map[string]int{"build": 1, "unit": 2, "lint": 1, "docs": 1}
	for id, n := range want {
		if spawnsPerStep[id] != n {
			t.Errorf("step %s: %d spawns under its span, want one per command (%d)", id, spawnsPerStep[id], n)
		}
	}
	if len(runs) != 1 || runs[0]["command"] != "run" {
		t.Fatalf("run records: %v", runs)
	}
	if attrs, _ := runs[0]["attrs"].(map[string]any); attrs["jobs"] == nil || attrs["gomaxprocs"] == nil {
		t.Fatalf("run attributes lack jobs and gomaxprocs: %v", runs[0])
	}
}

func TestTraceOffWritesNoFileAndNoSummary(t *testing.T) {
	dir := setup(t)
	commitAll(t, dir, "out/\n.shinsoku/\n")
	env := newEnv(t, dir)
	r := cli(t, env, "run")
	if r.code != app.ExitOK {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if strings.Contains(r.stderr, "trace    ") || strings.Contains(r.stdout, "trace    ") {
		t.Fatalf("a run without --trace printed a trace summary:\n%s%s", r.stdout, r.stderr)
	}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == "shadow" {
			return filepath.SkipDir
		}
		if err == nil && strings.HasSuffix(path, ".jsonl") {
			t.Errorf("a run without --trace wrote %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTraceFromTheEnvironmentStaysOutOfTheSteps(t *testing.T) {
	dir := t.TempDir()
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: env\n        run: env > seen.txt\n"
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, ".shinsoku/\nseen.txt\n")
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	t.Setenv(trace.Var, path)
	t.Chdir(dir)
	var out, errOut bytes.Buffer
	if code := app.Main([]string{"run"}, &out, &errOut); code != app.ExitOK {
		t.Fatalf("run: %d\n%s%s", code, out.String(), errOut.String())
	}
	seen, err := os.ReadFile(filepath.Join(dir, "seen.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(seen), trace.Var+"=") {
		t.Fatalf("the step saw %s; the trace must not reach a step or an input hash", trace.Var)
	}
	if recs := traceRecords(t, path); len(recs) == 0 || recs[len(recs)-1]["kind"] != "run" {
		t.Fatalf("%s did not turn the trace on: %v", trace.Var, recs)
	}
}

func TestTraceFlagNeedsAFile(t *testing.T) {
	env := newEnv(t, t.TempDir())
	for _, args := range [][]string{{"--trace"}, {"--trace="}, {"--trace", ""}} {
		if r := cli(t, env, args...); r.code != app.ExitUsage {
			t.Errorf("%q: exit %d, want %d", args, r.code, app.ExitUsage)
		}
	}
}

func traceRecords(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var r map[string]any
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("line %q is not JSON: %v", sc.Text(), err)
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
