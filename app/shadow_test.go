package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func ledgerOf(t *testing.T, env app.Env) []schema.ShadowEntry {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(env.Dir, ".shinsoku", "shadow", "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []schema.ShadowEntry
	for line := range strings.Lines(string(data)) {
		var e schema.ShadowEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

type standing struct {
	ID      string   `json:"id"`
	Streak  int      `json:"streak"`
	Total   int      `json:"total"`
	Misses  int      `json:"misses"`
	Flaky   []string `json:"flaky"`
	SavedMS int64    `json:"saved_ms"`
}

func standings(t *testing.T, env app.Env) map[string]standing {
	t.Helper()
	r := cli(t, env, "shadow", "status", "--json")
	if r.code != app.ExitOK {
		t.Fatalf("status: %d %s", r.code, r.stderr)
	}
	var v struct {
		Steps []standing `json:"steps"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &v); err != nil {
		t.Fatal(err)
	}
	out := map[string]standing{}
	for _, s := range v.Steps {
		out[s.ID] = s
	}
	return out
}

func count(list []string, id string) int {
	n := 0
	for _, s := range list {
		if s == id || strings.HasPrefix(s, id+"#") {
			n++
		}
	}
	return n
}

func TestShadowAgreementsExtendTheStreakAndReuseIdenticalSteps(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"docs/guide.md"}, nil)
	if r := cli(t, env, "shadow", "status"); r.code != app.ExitOK || !strings.Contains(r.stdout, "no shadow run yet") {
		t.Fatalf("empty status: %d %s", r.code, r.stdout)
	}
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "AGREE  web  selection unaffected, unaffected vs full passed") || !strings.Contains(r.stdout, "AGREE: the selection matched the full run on every step") {
		t.Fatalf("shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if count(ex.ran, "build") != 1 || count(ex.ran, "docs") != 1 || count(ex.ran, "web") != 1 {
		t.Fatalf("the full run reuses build and docs: %v", ex.ran)
	}
	e := ledgerOf(t, env)
	if len(e) != 1 || e[0].Commit != "abc1234" || e[0].Base != "0123456789abcdef" || e[0].Changed != 1 || !strings.HasPrefix(e[0].ChangedHash, "sha256:") || len(e[0].Steps) != 4 {
		t.Fatalf("ledger %+v", e)
	}
	full := runReport(t, cli(t, env, "report", e[0].FullRun, "--json"))
	for _, s := range full.Steps {
		if (s.ID == "build" || s.ID == "docs") && s.ReusedFrom != e[0].SelectedRun {
			t.Fatalf("%s must be reused from %s: %+v", s.ID, e[0].SelectedRun, s)
		}
	}
	ex.ran = nil
	if r := cli(t, env, "shadow", "--since", "main", "--executor", "script"); r.code != app.ExitOK {
		t.Fatalf("same change again: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if st := standings(t, env); st["web"].Streak != 1 || st["web"].Total != 2 || st["build"].Streak != 0 {
		t.Fatalf("one change counts once, and an affected step earns nothing: %+v", st)
	}
	env.Registry.Repo = fakeRepo{changes: port.Changes{Base: "0123456789abcdef", Files: []string{"docs/other.md"}}}
	ex.ran = nil
	if r := cli(t, env, "shadow", "--since", "main", "--executor", "script", "--independent-full"); r.code != app.ExitOK {
		t.Fatalf("second shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if count(ex.ran, "build") != 2 {
		t.Fatalf("--independent-full reruns everything: %v", ex.ran)
	}
	st := standings(t, env)
	if st["web"].Streak != 2 || st["test"].Streak != 2 || st["web"].Total != 3 {
		t.Fatalf("standings %+v", st)
	}
	text := cli(t, env, "shadow", "status")
	if !strings.Contains(text.stdout, "never trusted (no trust in the configuration)") || !strings.Contains(text.stdout, "web") {
		t.Fatalf("status:\n%s", text.stdout)
	}
}

func TestShadowMissWhenTheFullRunFailsInASkippedPackage(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"m/a/a.go"}, []string{"m/a"})
	writeLedger(t, env, agreed("c1", "test"), agreed("c2", "test"), agreed("c3", "test"))
	ex.failPkgs["m/b"] = -1
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
	if r.code != app.ExitFail {
		t.Fatalf("a miss exits 1: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	for _, want := range []string{
		"MISS   test  selection narrowed, passed vs full failed",
		"failed in the full run outside the selection: m/b, m/b.Test1; confirmed by a rerun",
		"changed: m/a/a.go",
		"MISS: the selection disagreed with the full run on 1 step of 4",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("missing %q in\n%s", want, r.stdout)
		}
	}
	st := standings(t, env)
	if st["test"].Streak != 0 || st["test"].Misses != 1 || st["test"].Total != 4 {
		t.Fatalf("a miss resets the streak: %+v", st["test"])
	}
}

func TestShadowFlakeDoesNotResetTheStreak(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"docs/guide.md"}, nil)
	writeLedger(t, env, agreed("c1", "web"), agreed("c2", "web"))
	ex.failures["web"] = 1
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
	if !strings.Contains(r.stdout, "FLAKY  web") || !strings.Contains(r.stdout, "the rerun of both sides agreed") {
		t.Fatalf("shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if count(ex.ran, "web") != 2 {
		t.Fatalf("the disputed step reruns once: %v", ex.ran)
	}
	st := standings(t, env)
	if st["web"].Streak != 2 || len(st["web"].Flaky) != 1 || st["web"].Misses != 0 {
		t.Fatalf("a flake leaves the streak: %+v", st["web"])
	}
	status := cli(t, env, "shadow", "status")
	if !strings.Contains(status.stdout, "flaky      web  abc1234: failed in the full run") {
		t.Fatalf("status:\n%s", status.stdout)
	}
	noConfirm := cli(t, env, "shadow", "--since", "main", "--executor", "script", "--confirm=false")
	if noConfirm.code != app.ExitOK {
		t.Fatalf("no failure left: %d\n%s", noConfirm.code, noConfirm.stdout)
	}
}

func TestShadowRefusesRunsOfDifferentTrees(t *testing.T) {
	env, _ := selectEnv(t, selectProject, []string{"docs/guide.md"}, nil)
	one, two := "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	for name, trees := range map[string][]string{
		"a file written by the selected run": {one, one, two},
		"a file written during the full run": {one, one, one, one, one, two},
	} {
		t.Run(name, func(t *testing.T) {
			env.Registry.Repo = fakeRepo{changes: port.Changes{Base: "0123456789abcdef", Files: []string{"docs/guide.md"}}, trees: &trees}
			r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
			if r.code != app.ExitFail || !strings.Contains(r.stderr, "the runs saw different files") || !strings.Contains(r.stderr, "nothing was written to the ledger") {
				t.Fatalf("shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
			}
			if _, err := os.Stat(filepath.Join(env.Dir, ".shinsoku", "shadow", "ledger.jsonl")); !os.IsNotExist(err) {
				t.Fatalf("a refused shadow writes no ledger line: %v", err)
			}
		})
	}
}

func TestShadowUnprovenStepExitsOneAndKeepsTheStreak(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"docs/guide.md"}, nil)
	writeLedger(t, env, agreed("c1", "docs"))
	ex.timeouts = map[string]int{"docs": 1}
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script", "--independent-full")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "UNPROVEN docs") || !strings.Contains(r.stdout, "docs timed-out in the selection") || !strings.Contains(r.stdout, "UNPROVEN: 1 step of 4 could not be compared") {
		t.Fatalf("shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if count(ex.ran, "docs") != 2 {
		t.Fatalf("an unproven step is not rerun as a disagreement: %v", ex.ran)
	}
	if st := standings(t, env); st["docs"].Streak != 1 || st["docs"].Misses != 0 {
		t.Fatalf("an unproven line leaves the streak: %+v", st["docs"])
	}
}

func TestShadowKeysTheLedgerByTreeAndReusedShardsPassTheirCheck(t *testing.T) {
	env, ex := selectEnv(t, selectProject, []string{"m/a/a.go"}, nil)
	env.Registry.Selectors["gotest"] = fakeSelector{all: "go.mod changed"}
	if r := cli(t, env, "run", "--executor", "script"); r.code != app.ExitOK {
		t.Fatalf("seed times: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	ex.ran = nil
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "AGREE  test  selection affected, passed vs full passed") {
		t.Fatalf("shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	e := ledgerOf(t, env)
	if len(e) != 1 || e[0].Tree != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" {
		t.Fatalf("the ledger line records the tree both runs saw: %+v", e)
	}
	full := runReport(t, cli(t, env, "report", e[0].FullRun, "--json"))
	reused := 0
	for _, s := range full.Steps {
		if s.SplitOf == "test" && s.ReusedFrom != "" {
			reused++
		}
		if s.ID == "test#check" {
			t.Fatalf("a reused shard keeps its results for the completeness check: %+v", s)
		}
	}
	if reused == 0 || full.Status != schema.StatusPassed || count(ex.ran, "test") != reused {
		t.Fatalf("the full run reuses the identical shards: %d reused, ran %v, status %s", reused, ex.ran, full.Status)
	}
}

func TestShadowRefusesRunsWhoseDirtyFlagDiffers(t *testing.T) {
	env, _ := selectEnv(t, selectProject, []string{"docs/guide.md"}, nil)
	dirty := []bool{false, false, true}
	env.Registry.Repo = fakeRepo{changes: port.Changes{Base: "0123456789abcdef", Files: []string{"docs/guide.md"}}, dirty: &dirty}
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
	if r.code != app.ExitFail || !strings.Contains(r.stderr, "dirty false vs head abc1234") || !strings.Contains(r.stderr, "nothing was written to the ledger") {
		t.Fatalf("shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestShadowAgreementOnACachedStepEarnsTrustBecauseTheFullRunIsFresh(t *testing.T) {
	yml := strings.Replace(selectProject, `flags: "-count=1"}`, `flags: ""}`, 1)
	yml = strings.Replace(yml, "run: go test -count=1 ./...", "run: go test ./...", 1)
	env, _ := selectEnv(t, yml, []string{"docs/guide.md"}, nil)
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "AGREE  test") || !strings.Contains(r.stdout, "AGREE  web") || strings.Contains(r.stdout, "UNPROVEN") {
		t.Fatalf("shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if st := standings(t, env); st["test"].Streak != 1 || st["web"].Streak != 1 {
		t.Fatalf("an agreement with a fresh full run earns a streak: %+v", st)
	}
	entry := ledgerOf(t, env)[0]
	data, err := os.ReadFile(filepath.Join(env.Dir, ".shinsoku", "runs", entry.FullRun, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var full schema.Report
	if err := json.Unmarshal(data, &full); err != nil {
		t.Fatal(err)
	}
	fresh := 0
	for _, s := range full.Steps {
		if s.ID != "test" && s.SplitOf != "test" {
			continue
		}
		if !strings.Contains(strings.Join(s.Run, " "), "-count=1") {
			t.Fatalf("the full run of %s must bypass go test's cache: %q", s.ID, s.Run)
		}
		fresh++
	}
	if fresh == 0 {
		t.Fatalf("the full run has no test step: %+v", full.Steps)
	}
	selected, err := os.ReadFile(filepath.Join(env.Dir, ".shinsoku", "runs", entry.SelectedRun, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(selected), "-count=1") {
		t.Fatalf("the selected side keeps the step as configured: %s", selected)
	}
}

func TestShadowAgreementOnAWrapperStepItCannotMakeFreshIsUnproven(t *testing.T) {
	yml := strings.Replace(selectProject, `flags: "-count=1"}`, `flags: "", command: "gotestsum {packages} -- {flags}"}`, 1)
	yml = strings.Replace(yml, "run: go test -count=1 ./...", "run: gotestsum ./... --", 1)
	env, _ := selectEnv(t, yml, []string{"docs/guide.md"}, nil)
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "UNPROVEN test") || !strings.Contains(r.stdout, "could not be made fresh") || !strings.Contains(r.stdout, "AGREE  web") {
		t.Fatalf("shadow: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if st := standings(t, env); st["test"].Streak != 0 || st["web"].Streak != 1 {
		t.Fatalf("an agreement of a step that may replay from go test's cache earns no streak: %+v", st)
	}
}

func TestShadowHashesTheInputsOfTheWholeGateOnBothSides(t *testing.T) {
	project := strings.Replace(selectProject, "        run: echo web\n", "        run: echo web\n        env: {WEB_MODE: strict}\n", 1)
	env, _ := selectEnv(t, project, []string{"docs/guide.md"}, nil)
	r := cli(t, env, "shadow", "--since", "main", "--executor", "script")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "AGREE  web  selection unaffected") {
		t.Fatalf("shadow with an unselected step env must still prove the same inputs: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	e := ledgerOf(t, env)[0]
	var inputs []string
	for _, name := range []string{e.SelectedRun, e.FullRun} {
		data, err := os.ReadFile(filepath.Join(env.Dir, ".shinsoku", "runs", name, "report.json"))
		if err != nil {
			t.Fatal(err)
		}
		var rep schema.Report
		if err := json.Unmarshal(data, &rep); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, rep.Inputs)
	}
	if inputs[0] == "" || inputs[0] != inputs[1] {
		t.Fatalf("inputs %q: the selection and the full run must hash the same gate", inputs)
	}
}
