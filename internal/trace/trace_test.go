package trace_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/trace"
)

func TestTracingOffAllocatesNothingOnTheHotPath(t *testing.T) {
	ctx := t.Context()
	cmd := &exec.Cmd{}
	allocs := testing.AllocsPerRun(200, func() {
		inner, sp := trace.Start(ctx, "step", "unit")
		sp.Str("status", "passed")
		sp.Int("exit", 0)
		trace.Note(inner, "jobs", 4)
		trace.File(inner, "write", "report.json")
		m := trace.Begin(inner)
		m.Done(cmd, nil)
		m.Detached(nil, nil)
		sp.End()
	})
	if allocs != 0 {
		t.Fatalf("tracing off allocated %v times per span; it must allocate nothing", allocs)
	}
	if trace.On(ctx) {
		t.Fatal("a context without a recorder reports tracing on")
	}
}

func TestTakeRemovesTheTraceVariableFromAnEnvironment(t *testing.T) {
	environ := []string{"PATH=/bin", "HOME=/home/x"}
	path, rest := trace.Take(environ)
	if path != "" || len(rest) != len(environ) || &rest[0] != &environ[0] {
		t.Fatalf("Take without %s: %q %q", trace.Var, path, rest)
	}
	path, rest = trace.Take([]string{"PATH=/bin", trace.Var + "=/tmp/a.jsonl", "HOME=/home/x", trace.Var + "=/tmp/b.jsonl"})
	if path != "/tmp/b.jsonl" || strings.Join(rest, " ") != "PATH=/bin HOME=/home/x" {
		t.Fatalf("Take: %q %q", path, rest)
	}
}

func TestTracingOnRecordsSpansSpawnsFilesAndTheRun(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "trace.jsonl")
	rec, err := trace.Open(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state.json")
	if err := os.WriteFile(state, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := trace.With(t.Context(), rec)
	if !trace.On(ctx) {
		t.Fatal("a context with a recorder reports tracing off")
	}
	outerCtx, outer := trace.Start(ctx, "execute", "check")
	innerCtx, inner := trace.Start(outerCtx, "step", "unit")
	inner.Int("exit", 0)
	inner.Str("status", "passed")
	out, err := trace.Output(innerCtx, exec.Command("go", "env", "GOROOT"))
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		t.Fatalf("go env GOROOT: %q %v", out, err)
	}
	if err := trace.Run(innerCtx, exec.Command(filepath.Join(dir, "no-such-program"))); err == nil {
		t.Fatal("running a missing program succeeded")
	}
	trace.File(innerCtx, "read", state)
	inner.End()
	outer.End()
	trace.Note(ctx, "jobs", 3)
	var summary bytes.Buffer
	if err := rec.Close("run", &summary); err != nil {
		t.Fatal(err)
	}

	recs := readRecords(t, path)
	byName := map[string]map[string]any{}
	var spawns, files, runs []map[string]any
	for _, r := range recs {
		if r["v"] != float64(trace.Schema) {
			t.Fatalf("record without schema %d: %v", trace.Schema, r)
		}
		switch r["kind"] {
		case "span":
			byName[r["phase"].(string)+"/"+r["name"].(string)] = r
		case "spawn":
			spawns = append(spawns, r)
		case "file":
			files = append(files, r)
		case "run":
			runs = append(runs, r)
		}
	}
	o, i := byName["execute/check"], byName["step/unit"]
	if o == nil || i == nil || o["parent"] != float64(0) || i["parent"] != o["id"] {
		t.Fatalf("spans are not nested outer then inner: %v", recs)
	}
	if attrs, _ := i["attrs"].(map[string]any); attrs["exit"] != float64(0) || attrs["status"] != "passed" {
		t.Fatalf("span attributes: %v", i)
	}
	if len(spawns) != 2 {
		t.Fatalf("want two spawns, got %v", spawns)
	}
	ok, missing := spawns[0], spawns[1]
	if ok["cmd"] != "go" || ok["args"] != "env GOROOT" || ok["exit"] != float64(0) || ok["parent"] != i["id"] {
		t.Fatalf("go spawn: %v", ok)
	}
	if missing["exit"] != float64(-1) || missing["error"] == nil || missing["parent"] != i["id"] {
		t.Fatalf("a program that cannot start is a spawn with exit -1 and its error: %v", missing)
	}
	if len(files) != 1 || files[0]["op"] != "read" || files[0]["bytes"] != float64(7) || files[0]["parent"] != i["id"] {
		t.Fatalf("file records: %v", files)
	}
	if len(runs) != 1 || runs[0]["command"] != "run" {
		t.Fatalf("run records: %v", runs)
	}
	if attrs, _ := runs[0]["attrs"].(map[string]any); attrs["jobs"] != float64(3) || attrs["gomaxprocs"] == nil {
		t.Fatalf("run attributes: %v", runs[0])
	}
	for _, line := range []string{"trace    " + path, "wall     ", "cpu      ", "spawns   ", " go x1 "} {
		if !strings.Contains(summary.String(), line) {
			t.Fatalf("summary lacks %q:\n%s", line, summary.String())
		}
	}
}

func TestTwoProcessesAppendToOneTraceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	for _, command := range []string{"plan", "test"} {
		rec, err := trace.Open(path, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		_, sp := trace.Start(trace.With(t.Context(), rec), "config", "load")
		sp.End()
		if err := rec.Close(command, nil); err != nil {
			t.Fatal(err)
		}
	}
	var commands []string
	for _, r := range readRecords(t, path) {
		if r["kind"] == "run" {
			commands = append(commands, r["command"].(string))
		}
	}
	if strings.Join(commands, " ") != "plan test" {
		t.Fatalf("run records %v: a second recorder must append, not truncate", commands)
	}
}

func readRecords(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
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
