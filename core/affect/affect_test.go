package affect_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/core/affect"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func TestGlobs(t *testing.T) {
	cases := []struct {
		globs []string
		file  string
		want  bool
	}{
		{[]string{"**/*.go"}, "main.go", true},
		{[]string{"**/*.go"}, "a/b/c.go", true},
		{[]string{"*.go"}, "a/c.go", false},
		{[]string{"src/**"}, "src/a/b.ts", true},
		{[]string{"src/**"}, "srcx/a.ts", false},
		{[]string{"src/"}, "src/a/b.ts", true},
		{[]string{"./docs/*.md"}, "docs/a.md", true},
		{[]string{"a/**/z.txt"}, "a/z.txt", true},
		{[]string{"a/**/z.txt"}, "a/b/c/z.txt", true},
		{[]string{"**/*.go", "!**/*_test.go"}, "a/x_test.go", false},
		{[]string{"**/*.go", "!**/*_test.go"}, "a/x.go", true},
		{[]string{"**/*.go", "!gen/**", "gen/keep.go"}, "gen/keep.go", true},
		{[]string{"!docs/**"}, "a.go", false},
		{[]string{"cmd/?/main.go"}, "cmd/x/main.go", true},
		{[]string{"[ab].txt"}, "b.txt", true},
	}
	for _, c := range cases {
		p, err := affect.Compile(c.globs)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := p.Match(c.file); got != c.want {
			t.Errorf("%v on %s: got %v, want %v", c.globs, c.file, got, c.want)
		}
	}
	for _, bad := range []string{"", "/abs/**", "[ab"} {
		if _, err := affect.Compile([]string{bad}); err == nil {
			t.Errorf("Compile(%q) must fail", bad)
		}
	}
}

func step(id string, opts ...func(*port.Step)) port.Step {
	s := port.Step{ID: id, Run: []string{"true"}}
	for _, o := range opts {
		o(&s)
	}
	return s
}

func inputs(globs ...string) func(*port.Step) {
	return func(s *port.Step) { s.Inputs = globs }
}

func selects(by string) func(*port.Step) {
	return func(s *port.Step) { s.Select = &port.Select{By: by} }
}

func splits(by string) func(*port.Step) {
	return func(s *port.Step) { s.Split = &port.Split{By: by, Target: time.Minute} }
}

func needs(ids ...string) func(*port.Step) {
	return func(s *port.Step) { s.Needs = ids }
}

type asked struct {
	files  map[string][]string
	answer map[string]port.Selection
}

func (a *asked) ask(s port.Step, files []string) port.Selection {
	a.files[s.ID] = files
	return a.answer[s.ID]
}

func decisions(t *testing.T, g port.Gate, files []string, answers map[string]port.Selection) (map[string]schema.StepSelection, string, *asked) {
	t.Helper()
	a := &asked{files: map[string][]string{}, answer: answers}
	got, all, err := affect.Decide(g, port.Changes{Files: files}, a.ask)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]schema.StepSelection{}
	for _, d := range got {
		out[d.ID] = d
	}
	return out, all, a
}

func TestDecideRules(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{
		step("bare"),
		step("docs", inputs("docs/**")),
		step("web", inputs("web/**", "!web/**/*.md")),
		step("test", inputs("**/*.go", "**/testdata/**"), selects("gotest"), splits("gotest")),
		step("unit", selects("gotest")),
		step("other", selects("gotest"), splits("pytest")),
	}}
	answers := map[string]port.Selection{
		"test":  {Units: []string{"m/a"}, Reason: "1 of 3 packages reached"},
		"unit":  {Units: []string{"m/a"}, Reason: "1 of 3 packages reached"},
		"other": {Units: []string{"m/a"}, Reason: "1 of 3 packages reached"},
	}
	got, all, a := decisions(t, g, []string{"a/a.go", "web/README.md", "notes.txt"}, answers)
	if all != "" {
		t.Fatalf("all %q", all)
	}
	want := map[string]string{
		"bare":  schema.DecisionAffected,
		"docs":  schema.DecisionUnaffected,
		"web":   schema.DecisionUnaffected,
		"test":  schema.DecisionNarrowed,
		"unit":  schema.DecisionAffected,
		"other": schema.DecisionAffected,
	}
	for id, d := range want {
		if got[id].Decision != d {
			t.Errorf("%s: %+v, want %s", id, got[id], d)
		}
	}
	if !strings.Contains(got["bare"].Rule, "no inputs and no select") || got["docs"].Rule != "inputs: no changed file matches" {
		t.Errorf("rules %q %q", got["bare"].Rule, got["docs"].Rule)
	}
	if !slices.Equal(a.files["test"], []string{"a/a.go"}) || len(a.files["unit"]) != 3 {
		t.Errorf("the selector must see only the files that match inputs: %v %v", a.files["test"], a.files["unit"])
	}
	if !slices.Equal(got["test"].Units, []string{"m/a"}) || !strings.Contains(got["unit"].Rule, "not split, so it runs whole") || !strings.Contains(got["other"].Rule, "split by pytest") {
		t.Errorf("%+v %+v %+v", got["test"], got["unit"], got["other"])
	}
}

func TestDecideSelectorAnswers(t *testing.T) {
	g := port.Gate{Steps: []port.Step{step("test", selects("gotest"), splits("gotest"))}}
	got, _, _ := decisions(t, g, []string{"go.sum"}, map[string]port.Selection{"test": {All: true, Reason: "go.sum changed"}})
	if got["test"].Decision != schema.DecisionAffected || got["test"].Rule != "gotest: go.sum changed" {
		t.Fatalf("all: %+v", got["test"])
	}
	got, _, _ = decisions(t, g, []string{"README.md"}, map[string]port.Selection{"test": {Reason: "no package of 3 reached"}})
	if got["test"].Decision != schema.DecisionUnaffected {
		t.Fatalf("none: %+v", got["test"])
	}
}

func TestAlwaysAndUnknownChangesReachEveryStep(t *testing.T) {
	g := port.Gate{Always: []string{"tools/**"}, Steps: []port.Step{step("docs", inputs("docs/**")), step("test", selects("gotest"))}}
	for _, c := range []struct {
		ch   port.Changes
		want string
	}{
		{port.Changes{Files: []string{"tools/versions.txt"}}, `always: "tools/**" matched tools/versions.txt`},
		{port.Changes{Files: []string{"shinsoku.yml"}}, `always: "shinsoku.yml" matched shinsoku.yml`},
		{port.Changes{Files: []string{"mise.toml"}}, `always: "mise.toml" matched mise.toml`},
		{port.Changes{Unknown: "no merge base"}, "changed files unknown: no merge base"},
	} {
		got, all, err := affect.Decide(g, c.ch, func(port.Step, []string) port.Selection {
			t.Fatal("the selector must not be asked when every step is affected")
			return port.Selection{}
		})
		if err != nil || all != c.want {
			t.Fatalf("all %q, want %q (%v)", all, c.want, err)
		}
		for _, d := range got {
			if d.Decision != schema.DecisionAffected {
				t.Fatalf("%+v must be affected", d)
			}
		}
	}
}

func TestTrustTurnsUntrustedSelectionsIntoFullRuns(t *testing.T) {
	sel := func() []schema.StepSelection {
		return []schema.StepSelection{
			{ID: "docs", Decision: schema.DecisionUnaffected, Rule: "inputs: no changed file matches"},
			{ID: "test", Decision: schema.DecisionNarrowed, Rule: "gotest: 1 of 3", Units: []string{"m/a"}},
			{ID: "bare", Decision: schema.DecisionAffected},
		}
	}
	never := sel()
	affect.Trust(never, map[string]int{"docs": 99}, 0, false)
	if never[0].Decision != schema.DecisionFull || !strings.Contains(never[0].Rule, "trust is not set") || never[1].Units != nil {
		t.Fatalf("no trust: %+v", never)
	}
	some := sel()
	affect.Trust(some, map[string]int{"docs": 3, "test": 2}, 3, false)
	if some[0].Decision != schema.DecisionUnaffected || some[0].Streak != 3 {
		t.Fatalf("docs at the threshold must be narrowed: %+v", some[0])
	}
	if some[1].Decision != schema.DecisionFull || !strings.Contains(some[1].Rule, "2 agreements in a row, trust needs 3") {
		t.Fatalf("test below the threshold must run full: %+v", some[1])
	}
	forced := sel()
	affect.Trust(forced, nil, 30, true)
	if forced[0].Decision != schema.DecisionUnaffected || forced[1].Decision != schema.DecisionNarrowed {
		t.Fatalf("forced: %+v", forced)
	}
}

func TestNeedsOfARunningStepRun(t *testing.T) {
	g := port.Gate{Steps: []port.Step{step("tools"), step("gen", needs("tools")), step("test", needs("gen")), step("docs")}}
	sel := []schema.StepSelection{
		{ID: "tools", Decision: schema.DecisionUnaffected, Rule: "inputs: no changed file matches"},
		{ID: "gen", Decision: schema.DecisionUnaffected, Rule: "inputs: no changed file matches"},
		{ID: "test", Decision: schema.DecisionNarrowed, Units: []string{"m/a"}},
		{ID: "docs", Decision: schema.DecisionUnaffected},
	}
	affect.Needs(g, sel)
	if sel[0].Decision != schema.DecisionAffected || sel[1].Decision != schema.DecisionAffected || !strings.HasPrefix(sel[1].Rule, "needed by test") {
		t.Fatalf("%+v", sel)
	}
	out, skipped, only := affect.Apply(g, sel)
	if len(out.Steps) != 3 || len(skipped) != 1 || skipped[0].ID != "docs" || !slices.Equal(only["test"], []string{"m/a"}) {
		t.Fatalf("apply %+v %+v %v", out.Steps, skipped, only)
	}
}

func TestHashIgnoresOrder(t *testing.T) {
	if affect.Hash([]string{"b", "a"}) != affect.Hash([]string{"a", "b"}) || affect.Hash([]string{"a"}) == affect.Hash([]string{"b"}) {
		t.Fatal("hash")
	}
}

func TestDecideNarrowsAPlaywrightStepSelectedByCoverageAndNamesItsOwnStreak(t *testing.T) {
	g := port.Gate{Steps: []port.Step{
		step("e2e", selects("playwright-coverage"), splits("playwright")),
		step("plain", selects("playwright"), splits("playwright")),
		step("wrong", selects("playwright-coverage"), splits("gotest")),
	}}
	answers := map[string]port.Selection{
		"e2e":   {Units: []string{"a"}, Reason: "1 of 3"},
		"plain": {Units: []string{"a"}, Reason: "1 of 3"},
		"wrong": {Units: []string{"a"}, Reason: "1 of 3"},
	}
	got, _, _ := decisions(t, g, []string{"src/app.ts"}, answers)
	if got["e2e"].Decision != schema.DecisionNarrowed || got["e2e"].Selector != "playwright-coverage" {
		t.Fatalf("e2e %+v", got["e2e"])
	}
	if got["plain"].Decision != schema.DecisionNarrowed || got["plain"].Selector != "" {
		t.Fatalf("a selector from before the ledger named it keeps no name: %+v", got["plain"])
	}
	if got["wrong"].Decision != schema.DecisionAffected {
		t.Fatalf("wrong %+v", got["wrong"])
	}
}

func TestOwnSelectorNamesTheVxcEngineOfGotestAndNotGoList(t *testing.T) {
	vxc := affect.OwnSelector(port.Step{Select: &port.Select{By: "gotest"}})
	if !strings.HasPrefix(vxc, "gotest/vxc ") {
		t.Fatalf("the default engine earns trust of its own: %q", vxc)
	}
	if got := affect.OwnSelector(port.Step{Select: &port.Select{By: "gotest", Options: map[string][]string{"engine": {"golist"}}}}); got != "" {
		t.Fatalf("go list shares the history recorded before engines: %q", got)
	}
	if got := affect.OwnSelector(port.Step{}); got != "" {
		t.Fatalf("no selector: %q", got)
	}
}
