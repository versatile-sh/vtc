package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

const splitProject = `version: 1
gates:
  check:
    steps:
      - id: tools
        run: echo tools
      - id: test
        run: go test -count=1 ./...
        needs: [tools]
        split: {by: gotest, local: shards, target: 2m, flags: "-count=1"}
      - id: after
        run: echo after
        needs: [test]
`

var seconds = map[string]int{"m/a": 100, "m/b": 60, "m/c": 50, "m/d": 40, "m/e": 30}

type listRunner struct{}

func (listRunner) Run(_ context.Context, _, name string, args ...string) ([]byte, error) {
	if name == "go" && slices.Equal(args, []string{"list", "./..."}) {
		return []byte("m/a\nm/b\nm/c\nm/d\nm/e\n"), nil
	}
	if name == "go" && slices.Equal(args, []string{"env", "GOFLAGS"}) {
		return []byte("\n"), nil
	}
	return nil, errors.New("exit status 1")
}

type streamExecutor struct {
	drop        string
	dropPackage string
}

func (e streamExecutor) Execute(_ context.Context, inv port.Invocation) port.Outcome {
	if err := os.WriteFile(inv.Log, []byte("$ "+strings.Join(inv.Step.Run, "; ")+"\n"), 0o644); err != nil {
		return port.Outcome{Status: schema.StatusFailed, Reason: err.Error()}
	}
	if inv.Results == "" {
		return port.Outcome{Status: schema.StatusPassed}
	}
	var lines []string
	words := strings.Fields(inv.Step.Run[0])
	if slices.Contains(words, "./...") {
		words = slices.Sorted(maps.Keys(seconds))
	}
	for _, word := range words {
		s, ok := seconds[word]
		if !ok || word == e.dropPackage {
			continue
		}
		lines = append(lines, fmt.Sprintf(`{"Action":"output","Package":%q,"Output":"ok  \t%s\n"}`, word, word))
		if word != e.drop {
			lines = append(lines, fmt.Sprintf(`{"Action":"pass","Package":%q,"Test":"Test1","Elapsed":%d}`, word, s))
		}
		lines = append(lines, fmt.Sprintf(`{"Action":"pass","Package":%q,"Elapsed":%d}`, word, s))
	}
	if err := os.WriteFile(inv.Results, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return port.Outcome{Status: schema.StatusFailed, Reason: err.Error()}
	}
	return port.Outcome{Status: schema.StatusPassed}
}

func splitEnv(t *testing.T, drop string) app.Env {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte(splitProject), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, ".shinsoku/\n")
	env := newEnv(t, dir)
	env.Registry.Splitters[gotestsplit.Name] = gotestsplit.Splitter{Runner: listRunner{}}
	env.Registry.Executors["stream"] = streamExecutor{drop: drop}
	return env
}

type planJSON struct {
	Waves [][]struct {
		ID         string   `json:"id"`
		Needs      []string `json:"needs"`
		SplitOf    string   `json:"split_of"`
		EstimateMS int64    `json:"estimate_ms"`
	} `json:"waves"`
	Splits []struct {
		Shards   int  `json:"shards"`
		Balanced bool `json:"balanced"`
	} `json:"splits"`
}

func planOf(t *testing.T, env app.Env, args ...string) planJSON {
	t.Helper()
	r := cli(t, env, append([]string{"plan", "--json"}, args...)...)
	if r.code != app.ExitOK {
		t.Fatalf("plan: %d %s%s", r.code, r.stdout, r.stderr)
	}
	var p planJSON
	if err := json.Unmarshal([]byte(r.stdout), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTimesAreRecordedThenBalanceTheNextPlan(t *testing.T) {
	env := splitEnv(t, "")
	first := cli(t, env, "plan", "--jobs", "2")
	if first.code != app.ExitOK || !strings.Contains(first.stdout, "test#02") || !strings.Contains(first.stdout, "split test by gotest: 2 shards") || !strings.Contains(first.stdout, "UNBALANCED: estimate: planned before its needs ran; shinsoku run plans it again once they pass; no recorded times yet") {
		t.Fatalf("first plan: %d\n%s%s", first.code, first.stdout, first.stderr)
	}
	run := cli(t, env, "run", "--executor", "stream", "--jobs", "2")
	if run.code != app.ExitOK || !strings.Contains(run.stdout, "times    test  10 units recorded in .shinsoku/times/test.json") {
		t.Fatalf("run: %d\n%s%s", run.code, run.stdout, run.stderr)
	}
	p := planOf(t, env)
	if len(p.Splits) != 1 || p.Splits[0].Shards != 3 || !p.Splits[0].Balanced {
		t.Fatalf("second plan splits %+v, want 3 balanced shards from the recorded 280s", p.Splits)
	}
	var estimates []int64
	for _, s := range p.Waves[1] {
		if s.SplitOf != "test" || !slices.Equal(s.Needs, []string{"tools"}) {
			t.Fatalf("shard %+v", s)
		}
		estimates = append(estimates, s.EstimateMS)
	}
	if !slices.Equal(estimates, []int64{100000, 90000, 90000}) {
		t.Fatalf("estimates %v", estimates)
	}
	if after := p.Waves[2][0]; after.ID != "after" || !slices.Equal(after.Needs, []string{"test#01", "test#02", "test#03"}) {
		t.Fatalf("after %+v must wait for every shard", after)
	}
	text := cli(t, env, "plan")
	if !strings.Contains(text.stdout, "test#01  est 1m40s  needs tools") || !strings.Contains(text.stdout, "est max 1m40s min 1m30s, balance 0.90") {
		t.Fatalf("text plan:\n%s", text.stdout)
	}
}

func TestSerialRunsTheUnsplitStepAndCompareProvesParity(t *testing.T) {
	env := splitEnv(t, "")
	serial := runReport(t, cli(t, env, "run", "--serial", "--executor", "stream", "--json"))
	if len(serial.Steps) != 3 || serial.Steps[1].ID != "test" || serial.Steps[1].Run[0] != `go test -json -count=1 ./... > "$SHINSOKU_RESULTS"` || serial.Steps[1].Results != "steps/test.json" {
		t.Fatalf("serial steps %+v", serial.Steps)
	}
	parallel := runReport(t, cli(t, env, "run", "--executor", "stream", "--json"))
	if len(parallel.Steps) != 5 || parallel.Steps[1].SplitOf != "test" || parallel.Steps[3].ID != "test#03" {
		t.Fatalf("parallel steps %+v", parallel.Steps)
	}
	log, err := os.ReadFile(filepath.Join(parallel.Dir, "steps", "test#01.log"))
	if err != nil || !strings.Contains(string(log), "ok  \tm/a") {
		t.Fatalf("shard log %q %v: the stream must be readable as text", log, err)
	}
	cmp := cli(t, env, "compare", serial.Name, parallel.Name)
	if cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "SAME  test  (passed, 1 part vs 3 parts, 5 tests agree)") || !strings.Contains(cmp.stdout, "SAME: 3 steps agree") {
		t.Fatalf("compare: %d\n%s%s", cmp.code, cmp.stdout, cmp.stderr)
	}
	dropped := splitEnv(t, "m/c")
	if err := os.CopyFS(filepath.Join(dropped.Dir, ".shinsoku"), os.DirFS(filepath.Join(env.Dir, ".shinsoku"))); err != nil {
		t.Fatal(err)
	}
	broken := runReport(t, cli(t, dropped, "run", "--executor", "stream", "--json"))
	diff := cli(t, dropped, "compare", serial.Name, broken.Name)
	if diff.code != app.ExitFail || !strings.Contains(diff.stdout, "DIFF  test: only in "+serial.Name+": m/c.Test1") {
		t.Fatalf("compare with a dropped test: %d\n%s%s", diff.code, diff.stdout, diff.stderr)
	}
}

func TestOnlyASplitStepRunsAllItsShards(t *testing.T) {
	env := splitEnv(t, "")
	rep := runReport(t, cli(t, env, "run", "test", "--executor", "stream", "--json"))
	var got []string
	for _, s := range rep.Steps {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, []string{"tools", "test#01", "test#02"}) {
		t.Fatalf("steps %v", got)
	}
}

type unplannable struct{ gotestsplit.Splitter }

func (unplannable) Plan(context.Context, port.SplitRequest) (port.SplitPlan, error) {
	return port.SplitPlan{}, errors.New("go list ./...: exit status 1: no required module provides package example.com/missing")
}

func TestRunFallsBackToTheUnsplitCommandWhenPlanningFails(t *testing.T) {
	env := splitEnv(t, "")
	env.Registry.Splitters[gotestsplit.Name] = unplannable{gotestsplit.Splitter{Runner: listRunner{}}}
	if p := cli(t, env, "plan"); p.code != app.ExitUsage || !strings.Contains(p.stderr, "no required module") {
		t.Fatalf("plan must stay strict: %d %s", p.code, p.stderr)
	}
	r := cli(t, env, "run", "--executor", "stream")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "split    test  cannot be planned, so it runs unsplit as one shard") || !strings.Contains(r.stdout, "ok       test#01") {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

type brokenSplitter struct{ gotestsplit.Splitter }

func (brokenSplitter) Verify(context.Context, port.SplitRequest) (port.SplitPlan, error) {
	return port.SplitPlan{}, errors.New("incomplete split: missing m/c")
}

func TestVerifyExitsOneOnABrokenPlan(t *testing.T) {
	env := splitEnv(t, "")
	ok := cli(t, env, "verify")
	if ok.code != app.ExitOK || !strings.Contains(ok.stdout, "ok    test: 2 shards by gotest cover every unit exactly once") || !strings.Contains(ok.stdout, "test: estimate") {
		t.Fatalf("verify: %d\n%s%s", ok.code, ok.stdout, ok.stderr)
	}
	env.Registry.Splitters[gotestsplit.Name] = brokenSplitter{gotestsplit.Splitter{Runner: listRunner{}}}
	bad := cli(t, env, "verify")
	if bad.code != app.ExitFail || !strings.Contains(bad.stdout, "FAIL  test: incomplete split: missing m/c") {
		t.Fatalf("verify: %d\n%s%s", bad.code, bad.stdout, bad.stderr)
	}
}

func TestUnknownSplitterIsAConfigurationError(t *testing.T) {
	env := splitEnv(t, "")
	delete(env.Registry.Splitters, gotestsplit.Name)
	r := cli(t, env, "run")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, `unknown splitter "gotest"`) {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
}
