package app_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/internal/timing"
)

const workersYML = `version: 1
gates:
  check:
    steps:
      - id: e2e
        run: npx cypress run
        split: {by: cypress, shards: 2, files: ["*.cy.js"]}
      - id: fixed
        run: npx cypress run --port 8080
        split: {by: cypress, shards: 2, files: ["*.cy.js"], args: ["--port", "8080"]}
      - id: api
        run: sh tool.sh .vtc a.cy.js b.cy.js
        split: {by: spec, shards: 2, files: ["*.cy.js"], command: "sh tool.sh {results} {specs}"}
`

func workersProject(t *testing.T) (string, app.Env) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"vtc.yml": workersYML, "a.cy.js": "", "b.cy.js": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, newEnv(t, dir)
}

func TestShardsThatCannotRunAtOnceAreRefused(t *testing.T) {
	_, env := workersProject(t)
	const howMany, which = "--workers takes how many shards run at once, at least 1 (fix: --workers 2)", "--shard takes the index of a shard, from 0, or several (fix: "
	refused := []struct{ task, args, want string }{
		{"e2e", "--workers 0", howMany},
		{"e2e", "--workers all", howMany},
		{"e2e", "", which},
		{"e2e", "--shard 0,", which},
		{"e2e", "--shard 0,0", "--shard 0,0 names shard 0 twice (fix: name each shard once)"},
		{"e2e", "--shard 0,2", "--shard 2: the plan has 2 shards, from 0 (fix: --shard 0 to 1)"},
		{"api", "--workers 2", `task "api" is split by: spec, and only shards of by: cypress run at once on one machine (fix: drop --workers, `},
	}
	if runtime.GOOS == "linux" {
		refused = append(refused, struct{ task, args, want string }{"fixed", "--workers 2", `task "fixed" gives Cypress a --port in args, and two of them cannot share it (fix: take it out, `})
	} else {
		refused = append(refused, struct{ task, args, want string }{"e2e", "--workers 2", "--workers runs several shards at once on Linux only; "})
	}
	for _, c := range refused {
		if r := cli(t, env, "spec", "plan", c.task, "--shards", "2"); r.code != app.ExitOK {
			t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
		}
		if r := cli(t, env, append([]string{"spec", "test"}, strings.Fields(c.args)...)...); r.code != app.ExitUsage || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%s %s: want exit 2 and %q, got %d\n%s%s", c.task, c.args, c.want, r.code, r.stdout, r.stderr)
		}
	}
}

func TestThePlanReadsAllTimesAsOnesOfTheLatestKind(t *testing.T) {
	dir, env := workersProject(t)
	at := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	times := timing.File{Schema: timing.Schema, Splitter: spec.Name, Step: "api"}
	for _, run := range []timing.Run{
		{At: at, Units: []timing.Result{{Unit: "a.cy.js", Milliseconds: 10_000, Pass: true}, {Unit: "b.cy.js", Milliseconds: 20_000, Pass: true}}},
		{At: at.Add(time.Hour), AtOnce: 2, Units: []timing.Result{{Unit: "a.cy.js", Milliseconds: 15_000, Pass: true}}},
	} {
		if err := times.Record(run); err != nil {
			t.Fatal(err)
		}
	}
	if err := timing.Write(filepath.Join(dir, "times.json"), times); err != nil {
		t.Fatal(err)
	}
	r := cli(t, env, "spec", "plan", "api", "--shards", "2", "--times", "times.json", "--json")
	plan, err := spec.ParsePlan([]byte(r.stdout))
	if err != nil {
		t.Fatalf("%v\n%s%s", err, r.stdout, r.stderr)
	}
	if want := []int64{15_000, 30_000}; plan.Specs[0].EstimateMS != want[0] || plan.Specs[1].EstimateMS != want[1] {
		t.Errorf("a.cy.js takes half as long again beside another shard, so b.cy.js must weigh %d too, got %+v", want[1], plan.Specs)
	}
}
