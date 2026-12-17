package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	gotestselect "github.com/versatile-sh/vtc/internal/selector/gotest"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

func TestHelpAndVersionGoToStdoutAndExitZero(t *testing.T) {
	env := newEnv(t, t.TempDir())
	for _, args := range [][]string{{"--help"}, {"help"}, {"run", "--help"}, {"help", "run"}, {"run", "-h"}, {"init", "--help"}, {"plan", "--help"}, {"ls", "--help"}, {"verify", "--help"}, {"report", "--help"}, {"compare", "--help"}, {"shadow", "--help"}, {"shadow", "status", "--help"}, {"--version"}, {"version"}} {
		r := cli(t, env, args...)
		if r.code != app.ExitOK || r.stdout == "" || r.stderr != "" {
			t.Fatalf("%v: %d\n%s%s", args, r.code, r.stdout, r.stderr)
		}
	}
	run := cli(t, env, "run", "--help").stdout
	for _, want := range []string{"usage: vtc run [step...] [flags]", "--filter <pattern>", "--concurrency, --jobs <n|N%>", "--cpus <n>", "--mem <size>"} {
		if !strings.Contains(run, want) {
			t.Fatalf("run help lacks %q:\n%s", want, run)
		}
	}
	if r := cli(t, env, "--version"); r.stdout != "vtc "+app.Version+"\n" {
		t.Fatalf("version %q", r.stdout)
	}
	if r := cli(t, env, "run", "--nope"); r.code != app.ExitUsage {
		t.Fatalf("an unknown flag stays a usage error: %d", r.code)
	}
}

func TestStepsNamedRunWithTheirNeeds(t *testing.T) {
	dir := setup(t)
	env := newEnv(t, dir)
	r := runReport(t, cli(t, env, "run", "unit", "--json"))
	if ids := stepIDs(r.Steps); !slices.Equal(ids, []string{"build", "unit"}) {
		t.Fatalf("named: %v", ids)
	}
	for args, want := range map[string]string{
		"run unit#01": `"unit#01" is a shard of unit`,
		"run nope":    `no step "nope" in gate check`,
		"run check":   `"check" is a gate, not a step`,
	} {
		r := cli(t, env, strings.Fields(args)...)
		if r.code != app.ExitUsage || !strings.Contains(r.stderr, want) {
			t.Fatalf("%s: %d %s", args, r.code, r.stderr)
		}
	}
}

func TestRunTakesNoRunnerFlag(t *testing.T) {
	env := newEnv(t, setup(t))
	for _, flag := range []string{"--only", "--continue", "--fail-fast", "--output-logs=none", "--summarize", "--no-cache", "--graph", "--dry"} {
		if r := cli(t, env, "run", flag); r.code != app.ExitUsage {
			t.Fatalf("%s: %d", flag, r.code)
		}
	}
	for _, command := range []string{"graph", "watch", "prune"} {
		if r := cli(t, env, command); r.code != app.ExitUsage || !strings.Contains(r.stderr, "unknown command") {
			t.Fatalf("%s: %d %s", command, r.code, r.stderr)
		}
	}
}

func TestCwdReadsAndWritesInThatDirectory(t *testing.T) {
	outer := t.TempDir()
	dir := filepath.Join(outer, "proj")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vtc.yml"), []byte(project), 0o644); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, outer)
	if r := cli(t, env, "run", "--cwd", "proj"); r.code != app.ExitOK {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, ".vtc", "runs")); err != nil {
		t.Fatalf("runs are kept under --cwd: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outer, ".vtc")); !os.IsNotExist(err) {
		t.Fatalf("nothing is written where vtc started: %v", err)
	}
	for _, args := range [][]string{{"report", "--cwd", "proj"}, {"ls", "--cwd", dir}, {"verify", "--cwd", "proj"}} {
		if r := cli(t, env, args...); r.code != app.ExitOK {
			t.Fatalf("%v: %d %s", args, r.code, r.stderr)
		}
	}
	if r := cli(t, env, "run", "--cwd", "nowhere"); r.code != app.ExitUsage || !strings.Contains(r.stderr, `--cwd "nowhere" is not a directory`) {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
}

func TestPlanPrintsTheWavesAndRunsNothing(t *testing.T) {
	env := newEnv(t, setup(t))
	plan := cli(t, env, "plan")
	if plan.code != app.ExitOK || !strings.Contains(plan.stdout, "check: 4 steps in 2 waves") {
		t.Fatalf("plan:\n%s", plan.stdout)
	}
	var view planJSON
	planOut := cli(t, env, "plan", "--json")
	if err := json.Unmarshal([]byte(planOut.stdout), &view); err != nil {
		t.Fatalf("%v\n%s", err, planOut.stdout)
	}
	if r := cli(t, env, "run", "--dry"); r.code != app.ExitUsage {
		t.Fatalf("run --dry is not a flag any more: %d", r.code)
	}
	if _, err := os.Stat(filepath.Join(env.Dir, ".vtc", "runs")); !os.IsNotExist(err) {
		t.Fatalf("a plan runs nothing: %v", err)
	}
}

func TestFilterNarrowsSplitsAndKeepsTheCompletenessCheck(t *testing.T) {
	env, ex := selectEnv(t, selectProject, nil, nil)
	env.Registry.Selectors["gotest"] = gotestselect.Selector{Runner: anyListRunner{}}
	r := cli(t, env, "run", "--filter", "m/a", "--filter=m/c", "--executor", "script", "--json")
	rep := runReport(t, r)
	if r.code != app.ExitOK || rep.Status != schema.StatusPassed {
		t.Fatalf("%d %s\n%s", r.code, rep.Status, r.stderr)
	}
	var shards []string
	for _, s := range rep.Steps {
		if s.SplitOf == "test" {
			shards = append(shards, strings.Join(s.Run, " "))
		}
	}
	joined := strings.Join(shards, " | ")
	if !strings.Contains(joined, "m/a") || !strings.Contains(joined, "m/c") || strings.Contains(joined, "m/b") || strings.Contains(joined, "./...") {
		t.Fatalf("shards %v", shards)
	}
	if ids := stepIDs(rep.Steps); slices.Contains(ids, "docs") || slices.Contains(ids, "web") || !slices.Contains(ids, "build") {
		t.Fatalf("steps without packages run only when needed: %v", ids)
	}
	if !strings.Contains(r.stderr, "filter   test  2 packages: m/a, m/c") || !strings.Contains(r.stderr, "filter   build  runs whole: a kept task needs it") {
		t.Fatalf("live:\n%s", r.stderr)
	}
	ex.leak = "m/b"
	leaked := cli(t, env, "run", "--filter", "m/a", "--executor", "script")
	if leaked.code != app.ExitFail || !strings.Contains(leaked.stdout, "unexpected m/b") {
		t.Fatalf("a package outside the filter fails the check: %d\n%s", leaked.code, leaked.stdout)
	}
	ex.leak = ""
	none := cli(t, env, "run", "--filter", "m/zzz", "--executor", "script")
	if none.code != app.ExitUsage || !strings.Contains(none.stderr, "--filter m/zzz matches no package of any task (tasks with packages: test)") {
		t.Fatalf("%d %s", none.code, none.stderr)
	}
	dry := cli(t, env, "plan", "--filter", "m/a")
	if !strings.Contains(dry.stdout, "filter   test  1 package: m/a") || !strings.Contains(dry.stdout, "narrowed to 1 unit") {
		t.Fatalf("dry:\n%s", dry.stdout)
	}
}

func TestFilterAndAffectedNarrowTogether(t *testing.T) {
	env, _ := selectEnv(t, selectProject, []string{"m/c/c.go"}, []string{"m/a", "m/c"})
	lister := gotestselect.Selector{Runner: anyListRunner{}}
	env.Registry.Selectors["gotest"] = filterOnly{lister, fakeSelector{units: []string{"m/a", "m/c"}}}
	rep := runReport(t, cli(t, env, "run", "--since", "main", "--force-selection", "--filter", "m/c", "--filter", "m/d", "--executor", "script", "--json"))
	var ran []string
	for _, s := range rep.Steps {
		if s.SplitOf == "test" {
			ran = append(ran, s.Run...)
		}
	}
	joined := strings.Join(ran, " ")
	if !strings.Contains(joined, "m/c") || strings.Contains(joined, "m/a") || strings.Contains(joined, "m/d") || rep.Status != schema.StatusPassed {
		t.Fatalf("affected m/a m/c, filtered m/c m/d: %s %v", rep.Status, ran)
	}
}

type filterOnly struct {
	gotestselect.Selector
	fakeSelector
}

func (f filterOnly) Select(ctx context.Context, req port.SelectRequest) (port.Selection, error) {
	return f.fakeSelector.Select(ctx, req)
}

func TestCompareDefaultsToTheReferenceAndTheLatestFullRun(t *testing.T) {
	dir := setup(t)
	commitAll(t, dir, ".vtc/\nout/\n")
	env := newEnv(t, dir)
	if r := cli(t, env, "compare"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "no serial run to compare against") {
		t.Fatalf("no runs: %d %s", r.code, r.stderr)
	}
	serial := runReport(t, cli(t, env, "run", "--serial", "--label", "reference", "--json"))
	parallel := runReport(t, cli(t, env, "run", "--json"))
	r := cli(t, env, "compare")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "comparing "+serial.Name+" (serial) with "+parallel.Name+" (parallel)") {
		t.Fatalf("%d\n%s%s", r.code, r.stdout, r.stderr)
	}
	one := cli(t, env, "compare", serial.Name)
	if one.code != app.ExitOK || !strings.Contains(one.stdout, "with "+parallel.Name) {
		t.Fatalf("%d\n%s%s", one.code, one.stdout, one.stderr)
	}
	if r := cli(t, env, "compare", "a", "b", "c"); r.code != app.ExitUsage {
		t.Fatalf("three runs: %d", r.code)
	}
}

func TestLsListsTasksAndTheirPackages(t *testing.T) {
	env, _ := selectEnv(t, selectProject, nil, nil)
	env.Registry.Selectors["gotest"] = gotestselect.Selector{Runner: anyListRunner{}}
	r := cli(t, env, "ls")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "check: 4 tasks") || !strings.Contains(r.stdout, "test   needs build  split gotest  select gotest  run go test -count=1 ./...") {
		t.Fatalf("%d\n%s%s", r.code, r.stdout, r.stderr)
	}
	pk := cli(t, env, "ls", "--packages")
	if !strings.Contains(pk.stdout, "5 packages: m/a m/b m/c m/d m/e") || !strings.Contains(pk.stdout, "packages: none (not a Go test task)") {
		t.Fatalf("%s%s", pk.stdout, pk.stderr)
	}
	var v struct {
		Tasks []struct {
			ID       string   `json:"id"`
			Packages []string `json:"packages"`
		} `json:"tasks"`
	}
	js := cli(t, env, "ls", "--packages", "--json")
	if err := json.Unmarshal([]byte(js.stdout), &v); err != nil || len(v.Tasks) != 4 || len(v.Tasks[3].Packages) != 5 {
		t.Fatalf("%v %s", err, js.stdout)
	}
}

func stepIDs(steps []schema.StepRun) []string {
	out := make([]string, 0, len(steps))
	for _, s := range steps {
		id := s.ID
		if s.SplitOf != "" {
			id = s.SplitOf
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func TestTheTaskRunnerConfigurationBesideVtcYmlStopsNothing(t *testing.T) {
	dir := setup(t)
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.json"), []byte(`{"tasks": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := cli(t, newEnv(t, dir), "ls"); r.code != app.ExitOK {
		t.Fatalf("ls beside shinsoku.json exited %d: %s", r.code, r.stderr)
	}
}

func TestTheTaskRunnerConfigurationIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.json"), []byte(`{"tasks": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"run"}, {"plan"}} {
		if r := cli(t, newEnv(t, dir), args...); r.code != app.ExitUsage || !strings.Contains(r.stderr, "configuration of the task runner (versatile-sh/shinsoku)") {
			t.Fatalf("%v: %d %s", args, r.code, r.stderr)
		}
	}
	if r := cli(t, newEnv(t, t.TempDir()), "run"); r.code != app.ExitUsage && r.code != app.ExitFail || !strings.Contains(r.stderr, "no vtc.yml in") {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
	if r := cli(t, newEnv(t, t.TempDir()), "init", "--format", "json"); r.code != app.ExitUsage {
		t.Fatalf("--format is gone: %d", r.code)
	}
}

func TestShadowWithoutBaseNeedsADefaultBranch(t *testing.T) {
	env, _ := selectEnv(t, selectProject, []string{"docs/guide.md"}, nil)
	r := cli(t, env, "shadow", "--executor", "script")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, "no default branch found") {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
}
