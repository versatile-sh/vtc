package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/core/affect"
	"github.com/versatile-sh/shinsoku/gitrepo"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	gotestselect "github.com/versatile-sh/shinsoku/selector/gotest"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

const selectProject = `version: 1
gates:
  check:
    steps:
      - id: build
        run: echo build
      - id: docs
        run: echo docs
        inputs: ["docs/**"]
      - id: web
        run: echo web
        inputs: ["web/**", "!web/**/*.md"]
      - id: test
        run: go test -count=1 ./...
        needs: [build]
        inputs: ["**/*.go"]
        select: gotest
        split: {by: gotest, target: 2m, flags: "-count=1", local: shards}
`

type fakeRepo struct {
	gitrepo.Repo
	changes port.Changes
	err     error
	trees   *[]string
	dirty   *[]bool
}

func (f fakeRepo) Changes(context.Context, string, string) (port.Changes, error) {
	return f.changes, f.err
}

func (f fakeRepo) Head(context.Context, string) (schema.Git, bool) {
	tree := "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	if f.trees != nil && len(*f.trees) > 0 {
		tree, *f.trees = (*f.trees)[0], (*f.trees)[1:]
	}
	dirty := false
	if f.dirty != nil && len(*f.dirty) > 0 {
		dirty, *f.dirty = (*f.dirty)[0], (*f.dirty)[1:]
	}
	return schema.Git{Head: "abc1234", Tree: tree, Dirty: dirty}, true
}

type fakeSelector struct {
	units []string
	all   string
}

func (f fakeSelector) Select(_ context.Context, req port.SelectRequest) (port.Selection, error) {
	if f.all != "" {
		return port.Selection{All: true, Reason: f.all}, nil
	}
	if len(f.units) == 0 {
		return port.Selection{Reason: fmt.Sprintf("no package reached by %d files", len(req.Changed))}, nil
	}
	return port.Selection{Units: f.units, Reason: fmt.Sprintf("%d of 5 packages reached", len(f.units))}, nil
}

type anyListRunner struct{}

func (anyListRunner) Run(_ context.Context, _, name string, args ...string) ([]byte, error) {
	if name == "go" && slices.Equal(args, []string{"env", "GOFLAGS"}) {
		return []byte("\n"), nil
	}
	if name != "go" || len(args) < 2 || args[0] != "list" {
		return nil, fmt.Errorf("exit status 1")
	}
	if slices.Equal(args[1:], []string{"./..."}) {
		return []byte("m/a\nm/b\nm/c\nm/d\nm/e\n"), nil
	}
	return []byte(strings.Join(args[1:], "\n") + "\n"), nil
}

type scriptExecutor struct {
	mu       sync.Mutex
	failures map[string]int
	failPkgs map[string]int
	leak     string
	timeouts map[string]int
	ran      []string
}

func (e *scriptExecutor) take(m map[string]int, key string) bool {
	n, ok := m[key]
	if !ok || n == 0 {
		return false
	}
	if n > 0 {
		m[key] = n - 1
	}
	return true
}

func (e *scriptExecutor) Execute(_ context.Context, inv port.Invocation) port.Outcome {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ran = append(e.ran, inv.Step.ID)
	if err := os.WriteFile(inv.Log, []byte("$ "+strings.Join(inv.Step.Run, "; ")+"\n"), 0o644); err != nil {
		return port.Outcome{Status: schema.StatusFailed, Reason: err.Error()}
	}
	id := inv.Step.ID
	if inv.Step.SplitOf != "" {
		id = inv.Step.SplitOf
	}
	if inv.Results == "" {
		if e.take(e.timeouts, id) {
			return port.Outcome{Status: schema.StatusTimedOut, ExitCode: schema.NoExit, Reason: "timed out"}
		}
		if e.take(e.failures, id) {
			return port.Outcome{Status: schema.StatusFailed, ExitCode: 1, Reason: "exited 1"}
		}
		return port.Outcome{Status: schema.StatusPassed}
	}
	words := strings.Fields(inv.Step.Run[0])
	if slices.Contains(words, "./...") {
		words = slices.Sorted(maps.Keys(seconds))
	}
	if e.leak != "" && inv.Step.SplitOf != "" {
		words = append(words, e.leak)
	}
	var lines []string
	failed := false
	for _, w := range words {
		s, ok := seconds[w]
		if !ok {
			continue
		}
		result := "pass"
		if e.take(e.failPkgs, w) {
			result, failed = "fail", true
		}
		lines = append(lines, fmt.Sprintf(`{"Action":%q,"Package":%q,"Test":"Test1","Elapsed":%d}`, result, w, s), fmt.Sprintf(`{"Action":%q,"Package":%q,"Elapsed":%d}`, result, w, s))
	}
	if err := os.WriteFile(inv.Results, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return port.Outcome{Status: schema.StatusFailed, Reason: err.Error()}
	}
	if failed {
		return port.Outcome{Status: schema.StatusFailed, ExitCode: 1, Reason: "exited 1"}
	}
	return port.Outcome{Status: schema.StatusPassed}
}

func selectEnv(t *testing.T, gateYML string, files []string, units []string) (app.Env, *scriptExecutor) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte(gateYML), 0o644); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir)
	env.Registry.Repo = fakeRepo{changes: port.Changes{Base: "0123456789abcdef", Files: files}}
	env.Registry.Splitters[gotestsplit.Name] = gotestsplit.Splitter{Runner: anyListRunner{}}
	env.Registry.Selectors["gotest"] = fakeSelector{units: units}
	ex := &scriptExecutor{failures: map[string]int{}, failPkgs: map[string]int{}}
	env.Registry.Executors["script"] = ex
	return env, ex
}

func statuses(r runJSON) map[string]schema.Status {
	out := map[string]schema.Status{}
	for _, s := range r.Steps {
		out[s.ID] = s.Status
	}
	return out
}

func TestRunSinceWithoutTrustRunsEveryStepInFullAndSaysWhy(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"docs/guide.md"}, nil)
	r := cli(t, env, "run", "--since", "main", "--executor", "script")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "full       web  selection not trusted yet (trust is not set in shinsoku.yml); it said inputs: no changed file matches") {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !slices.Contains(ex.ran, "web") || !slices.Contains(ex.ran, "test#01") {
		t.Fatalf("every step must run in full: %v", ex.ran)
	}
}

func TestForcedSelectionRecordsUnaffectedStepsWithTheirReason(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"docs/guide.md", "web/README.md"}, nil)
	rep := runReport(t, cli(t, env, "run", "--affected", "--base", "main", "--force-selection", "--executor", "script", "--json"))
	want := map[string]schema.Status{"build": schema.StatusPassed, "docs": schema.StatusPassed, "web": schema.StatusUnaffected, "test": schema.StatusUnaffected}
	if got := statuses(rep); !maps.Equal(got, want) || rep.Status != schema.StatusPassed {
		t.Fatalf("statuses %v, run %s", got, rep.Status)
	}
	if slices.Contains(ex.ran, "web") || rep.Selection == nil || !rep.Selection.Forced || rep.Selection.Changed != 2 || rep.Selection.Base != "0123456789abcdef" {
		t.Fatalf("ran %v selection %+v", ex.ran, rep.Selection)
	}
	if ids := []string{rep.Steps[0].ID, rep.Steps[1].ID, rep.Steps[2].ID, rep.Steps[3].ID}; !slices.Equal(ids, []string{"build", "docs", "web", "test"}) {
		t.Fatalf("records keep file order: %v", ids)
	}
	text := cli(t, env, "report")
	if !strings.Contains(text.stdout, "UNAFFECTED web: inputs: no changed file matches") || !strings.Contains(text.stdout, "UNAFFECTED test: inputs: no changed file matches") || !strings.Contains(text.stdout, "2 steps unaffected; forced") {
		t.Fatalf("report:\n%s", text.stdout)
	}
	if strings.Contains(text.stdout, "\nUNAFFECTED web:") && strings.Contains(text.stdout, "log ") && strings.Contains(text.stdout, "web.log") {
		t.Fatalf("an unaffected step has no failure block:\n%s", text.stdout)
	}
	live := cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script")
	if live.code != app.ExitOK || !strings.Contains(live.stdout, "PASSED in ") || !strings.Contains(live.stdout, "(2 ran, 2 unaffected)") {
		t.Fatalf("live: %d\n%s", live.code, live.stdout)
	}
}

func TestNothingAffectedExitsZeroAndSaysSo(t *testing.T) {
	yml := strings.Replace(selectProject, "      - id: build\n        run: echo build\n", "      - id: build\n        run: echo build\n        inputs: [\"cmd/**\"]\n", 1)
	env, ex := selectEnv(t, yml, []string{"README.md"}, nil)
	r := cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "NOTHING AFFECTED: 4 steps unaffected, none ran") || len(ex.ran) != 0 {
		t.Fatalf("run: %d ran %v\n%s%s", r.code, ex.ran, r.stdout, r.stderr)
	}
	rep := runReport(t, cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script", "--json"))
	if rep.Status != schema.StatusUnaffected || rep.Passed() {
		t.Fatalf("a run where nothing ran is %s, never passed", rep.Status)
	}
	p := cli(t, env, "plan", "--since", "main", "--force-selection")
	if p.code != app.ExitOK || !strings.Contains(p.stdout, "nothing affected: no step would run") {
		t.Fatalf("plan: %d\n%s%s", p.code, p.stdout, p.stderr)
	}
}

func TestAFailingStepStillFailsARunWithUnaffectedSteps(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"docs/guide.md"}, nil)
	ex.failures["docs"] = -1
	r := cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "FAILED in ") || !strings.Contains(r.stdout, "2 unaffected") {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestSelectedUnitsNarrowTheShards(t *testing.T) {
	env, _ := selectEnv(t, selectProject, []string{"m/c/c.go"}, []string{"m/a", "m/c"})
	rep := runReport(t, cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script", "--json"))
	var shards []string
	for _, s := range rep.Steps {
		if s.SplitOf == "test" {
			shards = append(shards, s.Run[0])
		}
	}
	joined := strings.Join(shards, " | ")
	if len(shards) == 0 || !strings.Contains(joined, "m/a") || !strings.Contains(joined, "m/c") || strings.Contains(joined, "m/b") || strings.Contains(joined, "./...") {
		t.Fatalf("shards %v", shards)
	}
	p := cli(t, env, "plan", "--since", "main", "--force-selection")
	if !strings.Contains(p.stdout, "narrowed    test  gotest: 2 of 5 packages reached [m/a m/c]") || !strings.Contains(p.stdout, "narrowed to 2 units by the selection or --filter") {
		t.Fatalf("plan:\n%s%s", p.stdout, p.stderr)
	}
	planJSON := cli(t, env, "plan", "--since", "main", "--force-selection", "--json")
	var view struct {
		Selection schema.Selection `json:"selection"`
	}
	if err := json.Unmarshal([]byte(planJSON.stdout), &view); err != nil || len(view.Selection.Steps) != 4 {
		t.Fatalf("plan json %v %s", err, planJSON.stdout)
	}
}

func writeLedger(t *testing.T, env app.Env, entries ...schema.ShadowEntry) {
	t.Helper()
	path := filepath.Join(env.Dir, ".shinsoku", "shadow", "ledger.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func agreed(commit string, ids ...string) schema.ShadowEntry {
	e := schema.ShadowEntry{Schema: schema.LedgerSchema, Gate: "check", Commit: commit, ChangedHash: "sha256:" + commit}
	for _, id := range ids {
		e.Steps = append(e.Steps, schema.ShadowStep{ID: id, Decision: schema.DecisionUnaffected, Verdict: schema.VerdictAgree})
	}
	return e
}

func TestTrustThresholdSwitchesAStepFromFullToNarrowed(t *testing.T) {
	yml := strings.Replace(selectProject, "  check:\n", "  check:\n    trust: {agreements: 2}\n", 1)
	env, ex := selectEnv(t, yml, []string{"docs/guide.md"}, nil)
	first := agreed("c1", "web", "test")
	for i := range first.Steps {
		if first.Steps[i].ID == "test" {
			first.Steps[i].Selector = affect.OwnSelector(port.Step{Select: &port.Select{By: "gotest"}})
		}
	}
	writeLedger(t, env, first, agreed("c2", "web"))
	rep := runReport(t, cli(t, env, "run", "--since", "main", "--executor", "script", "--json"))
	got := statuses(rep)
	if got["web"] != schema.StatusUnaffected || got["test#01"] != schema.StatusPassed {
		t.Fatalf("web at 2 agreements is narrowed, test at 1 runs full: %v", got)
	}
	for _, d := range rep.Selection.Steps {
		if d.ID == "test" && (d.Decision != schema.DecisionFull || d.Streak != 1 || !strings.Contains(d.Rule, "1 agreements in a row, trust needs 2")) {
			t.Fatalf("test %+v", d)
		}
	}
	if slices.Contains(ex.ran, "web") {
		t.Fatalf("ran %v", ex.ran)
	}
}

func TestSinceUsageErrors(t *testing.T) {
	env, _ := selectEnv(t, selectProject, nil, nil)
	for _, args := range [][]string{
		{"run", "--force-selection"},
		{"run", "--since", "main", "--serial"},
		{"plan", "--force-selection"},
		{"shadow"},
	} {
		if r := cli(t, env, args...); r.code != app.ExitUsage {
			t.Errorf("%v: %d %s", args, r.code, r.stderr)
		}
	}
	env.Registry.Repo = fakeRepo{err: fmt.Errorf("--since %q is not a commit: %w", "nope", port.ErrInvalid)}
	if r := cli(t, env, "run", "--since", "nope"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "is not a commit") {
		t.Errorf("unknown rev: %d %s", r.code, r.stderr)
	}
	delete(env.Registry.Selectors, "gotest")
	if r := cli(t, env, "plan", "--since", "main"); r.code != app.ExitUsage || !strings.Contains(r.stderr, `unknown selector "gotest"`) {
		t.Errorf("unknown selector: %d %s", r.code, r.stderr)
	}
}

func TestUnknownChangesRunEverything(t *testing.T) {
	env, _ := selectEnv(t, selectProject, nil, nil)
	env.Registry.Repo = fakeRepo{changes: port.Changes{Unknown: "main and HEAD have no merge base"}}
	rep := runReport(t, cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script", "--json"))
	if got := statuses(rep); got["web"] != schema.StatusPassed || got["docs"] != schema.StatusPassed || !strings.Contains(rep.Selection.All, "no merge base") {
		t.Fatalf("%v %+v", got, rep.Selection)
	}
}

func TestANarrowedSplitFailsItsCheckWhenAnExcludedPackageRuns(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"m/c/c.go"}, []string{"m/a", "m/c"})
	rep := runReport(t, cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script", "--json"))
	if rep.Status != schema.StatusPassed {
		t.Fatalf("a narrowed run that ran the selected packages passes its check: %s %+v", rep.Status, rep.Steps)
	}
	ex.leak = "m/b"
	rep = runReport(t, cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script", "--json"))
	var check *schema.StepRun
	for i, s := range rep.Steps {
		if s.ID == "test#check" {
			check = &rep.Steps[i]
		}
	}
	if rep.Status != schema.StatusFailed || check == nil || check.Status != schema.StatusFailed || !strings.Contains(check.Reason, "unexpected m/b") {
		t.Fatalf("the check judges against the selected packages: %s %+v", rep.Status, check)
	}
}

func TestAnUnaffectedSplitStepWithARefusedFlagStillFailsTheSelection(t *testing.T) {
	yml := strings.Replace(selectProject, `flags: "-count=1"`, `flags: "-count=1 -failfast"`, 1)
	yml = strings.Replace(yml, "run: go test -count=1 ./...", "run: go test -count=1 -failfast ./...", 1)
	env, ex := selectEnv(t, yml, []string{"docs/guide.md"}, nil)
	for _, args := range [][]string{
		{"run", "--since", "main", "--force-selection", "--executor", "script"},
		{"plan", "--since", "main", "--force-selection"},
		{"shadow", "--since", "main", "--executor", "script"},
	} {
		r := cli(t, env, args...)
		if r.code != app.ExitUsage || !strings.Contains(r.stderr, "-failfast") || len(ex.ran) != 0 {
			t.Fatalf("%s: %d ran %v\n%s%s", args[0], r.code, ex.ran, r.stdout, r.stderr)
		}
	}
}

func TestSelectOptionsThatDifferFromTheSplitAreRefused(t *testing.T) {
	for name, sel := range map[string]string{
		"packages": `select: {by: gotest, packages: ["./sub/..."]}`,
		"flags":    `select: {by: gotest, flags: "-tags=other"}`,
	} {
		t.Run(name, func(t *testing.T) {
			yml := strings.Replace(selectProject, "select: gotest", sel, 1)
			env, ex := selectEnv(t, yml, []string{"m/a/a.go"}, nil)
			env.Registry.Selectors["gotest"] = gotestselect.Selector{Runner: anyListRunner{}}
			r := cli(t, env, "run", "--since", "main", "--force-selection", "--executor", "script")
			if r.code != app.ExitUsage || !strings.Contains(r.stderr, "select "+name+" that differ from its gotest split") || len(ex.ran) != 0 {
				t.Fatalf("run: %d ran %v\n%s%s", r.code, ex.ran, r.stdout, r.stderr)
			}
		})
	}
}
