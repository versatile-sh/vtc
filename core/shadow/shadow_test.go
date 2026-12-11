package shadow_test

import (
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/core/compare"
	"github.com/versatile-sh/shinsoku/core/shadow"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func rec(id, splitOf string, st schema.Status, wall int64) schema.StepRun {
	return schema.StepRun{ID: id, SplitOf: splitOf, Status: st, WallMS: wall}
}

func group(results ...string) compare.Group {
	var g compare.Group
	for i := 0; i+1 < len(results); i += 2 {
		g.Tests = append(g.Tests, port.TestResult{Name: results[i], Result: results[i+1]})
	}
	return g
}

var sel = []schema.StepSelection{
	{ID: "lint", Decision: schema.DecisionUnaffected},
	{ID: "test", Decision: schema.DecisionNarrowed, Units: []string{"m/a"}},
}

func verdicts(selected, full shadow.Side) map[string]schema.ShadowStep {
	out := map[string]schema.ShadowStep{}
	for _, s := range shadow.Compare(sel, selected, full) {
		out[s.ID] = s
	}
	return out
}

func TestAgreementWhenEveryFailureIsInsideTheSelection(t *testing.T) {
	selected := shadow.Side{
		Steps: []schema.StepRun{rec("lint", "", schema.StatusUnaffected, 0), rec("test#01", "test", schema.StatusFailed, 100)},
		Tests: map[string]compare.Group{"test": group("m/a.TestX", "fail", "m/a.TestY", "pass")},
	}
	full := shadow.Side{
		Steps: []schema.StepRun{rec("lint", "", schema.StatusPassed, 300), rec("test#01", "test", schema.StatusFailed, 400), rec("test#02", "test", schema.StatusPassed, 500)},
		Tests: map[string]compare.Group{"test": group("m/a.TestX", "fail", "m/a.TestY", "pass", "m/b.TestZ", "pass")},
	}
	got := verdicts(selected, full)
	if got["lint"].Verdict != schema.VerdictAgree || got["lint"].Selected || got["lint"].SavedMS != 300 {
		t.Fatalf("lint %+v", got["lint"])
	}
	if got["test"].Verdict != schema.VerdictAgree || !got["test"].Selected || got["test"].SavedMS != 800 || got["test"].FullStatus != schema.StatusFailed {
		t.Fatalf("test %+v", got["test"])
	}
}

func TestMissWhenTheFullRunFailsOutsideTheSelection(t *testing.T) {
	selected := shadow.Side{
		Steps: []schema.StepRun{rec("lint", "", schema.StatusUnaffected, 0), rec("test#01", "test", schema.StatusPassed, 100)},
		Tests: map[string]compare.Group{"test": group("m/a.TestX", "pass")},
	}
	full := shadow.Side{
		Steps: []schema.StepRun{rec("lint", "", schema.StatusFailed, 300), rec("test#01", "test", schema.StatusFailed, 400)},
		Tests: map[string]compare.Group{"test": group("m/a.TestX", "pass", "m/b.TestZ", "fail")},
	}
	got := verdicts(selected, full)
	if got["lint"].Verdict != schema.VerdictMiss || !strings.Contains(got["lint"].Reason, "the selection did not run it") {
		t.Fatalf("lint %+v", got["lint"])
	}
	if got["test"].Verdict != schema.VerdictMiss || !strings.Contains(got["test"].Reason, "outside the selection: m/b.TestZ") {
		t.Fatalf("test %+v", got["test"])
	}
	if d := shadow.Disputed(shadow.Compare(sel, selected, full)); len(d) != 2 {
		t.Fatalf("disputed %v", d)
	}
}

func TestDifferWhenOnlyTheSelectionFails(t *testing.T) {
	selected := shadow.Side{Steps: []schema.StepRun{rec("test#01", "test", schema.StatusFailed, 100)}, Tests: map[string]compare.Group{"test": group("m/a.TestX", "fail")}}
	full := shadow.Side{Steps: []schema.StepRun{rec("lint", "", schema.StatusPassed, 1), rec("test#01", "test", schema.StatusPassed, 400)}, Tests: map[string]compare.Group{"test": group("m/a.TestX", "pass")}}
	got := verdicts(selected, full)
	if got["test"].Verdict != schema.VerdictDiffer || !strings.Contains(got["test"].Reason, "failed in the selection, passed in the full run (m/a.TestX)") {
		t.Fatalf("test %+v", got["test"])
	}
}

func TestConfirmMarksADisagreementThatDoesNotComeBackFlaky(t *testing.T) {
	first := []schema.ShadowStep{
		{ID: "lint", Verdict: schema.VerdictMiss, Reason: "failed in the full run"},
		{ID: "test", Verdict: schema.VerdictMiss, Reason: "outside"},
		{ID: "vet", Verdict: schema.VerdictAgree},
	}
	again := []schema.ShadowStep{{ID: "lint", Verdict: schema.VerdictAgree}, {ID: "test", Verdict: schema.VerdictMiss}}
	got := shadow.Confirm(first, again)
	if got[0].Verdict != schema.VerdictFlaky || got[1].Verdict != schema.VerdictMiss || !strings.Contains(got[1].Reason, "confirmed by a rerun") || got[2].Verdict != schema.VerdictAgree {
		t.Fatalf("%+v", got)
	}
}

func entry(gate, commit string, verdicts map[string]string) schema.ShadowEntry {
	e := schema.ShadowEntry{Gate: gate, Commit: commit, ChangedHash: "sha256:" + commit}
	for _, id := range []string{"lint", "test"} {
		if v, ok := verdicts[id]; ok {
			e.Steps = append(e.Steps, schema.ShadowStep{ID: id, Decision: schema.DecisionNarrowed, Verdict: v, SavedMS: 1000, Reason: v + " reason"})
		}
	}
	return e
}

func TestOnlyAgreementsThatTestedTheSelectionCountOncePerChange(t *testing.T) {
	affected := entry("check", "c1", map[string]string{"lint": schema.VerdictAgree})
	affected.Steps[0].Decision = schema.DecisionAffected
	entries := []schema.ShadowEntry{
		affected,
		entry("check", "c2", map[string]string{"lint": schema.VerdictAgree}),
		entry("check", "c2", map[string]string{"lint": schema.VerdictAgree}),
		entry("check", "c3", map[string]string{"lint": schema.VerdictMiss}),
		entry("check", "c3", map[string]string{"lint": schema.VerdictMiss}),
	}
	got := shadow.Standings(entries[:3], "check")[0]
	if got.Streak != 1 || got.Agreements != 1 || got.Total != 3 {
		t.Fatalf("an affected step tests nothing and one change counts once: %+v", got)
	}
	got = shadow.Standings(entries, "check")[0]
	if got.Streak != 0 || got.Misses != 2 {
		t.Fatalf("every miss counts: %+v", got)
	}
}

func TestStandingsCountStreaksMissesAndFlakes(t *testing.T) {
	entries := []schema.ShadowEntry{
		entry("check", "c1", map[string]string{"lint": schema.VerdictAgree, "test": schema.VerdictAgree}),
		entry("check", "c2", map[string]string{"lint": schema.VerdictAgree, "test": schema.VerdictMiss}),
		entry("other", "c2", map[string]string{"lint": schema.VerdictMiss}),
		entry("check", "c3", map[string]string{"lint": schema.VerdictFlaky, "test": schema.VerdictAgree}),
		entry("check", "c4", map[string]string{"lint": schema.VerdictAgree, "test": schema.VerdictDiffer}),
		entry("check", "c5", map[string]string{"test": schema.VerdictAgree}),
	}
	got := shadow.Standings(entries, "check")
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	lint, test := got[0], got[1]
	if lint.Streak != 3 || lint.Agreements != 3 || lint.Misses != 0 || len(lint.Flakes) != 1 || lint.Total != 4 || lint.SavedMS != 4000 {
		t.Fatalf("lint %+v: a flake neither resets nor extends the streak", lint)
	}
	if test.Streak != 1 || test.Misses != 2 || test.Agreements != 3 || test.LastMiss != "c4: differ reason" {
		t.Fatalf("test %+v: a miss and a differ reset the streak", test)
	}
	if s := shadow.Streaks(entries, "check"); s["lint"] != 3 || s["test"] != 1 {
		t.Fatalf("streaks %v", s)
	}
}

func pkgs(results ...string) compare.Group {
	var g compare.Group
	for i := 0; i+1 < len(results); i += 2 {
		g.Packages = append(g.Packages, port.TestResult{Name: results[i], Result: results[i+1], Package: results[i]})
	}
	return g
}

func with(g compare.Group, pkg, test, result string) compare.Group {
	g.Tests = append(g.Tests, port.TestResult{Name: pkg + "." + test, Result: result, Package: pkg})
	return g
}

func TestPackageResultsDecideTheVerdict(t *testing.T) {
	cases := []struct {
		name          string
		sel, full     compare.Group
		selSt, fullSt schema.Status
		verdict       string
		reason        string
	}{
		{"a package that failed to build outside the selection is a miss, even when the selection failed too",
			with(pkgs("m/a", "fail"), "m/a", "TestX", "fail"), with(pkgs("m/a", "fail", "m/b", "build-failed"), "m/a", "TestX", "fail"),
			schema.StatusFailed, schema.StatusFailed, schema.VerdictMiss, "outside the selection: m/b"},
		{"a package result that differs on a package both ran is a differ",
			pkgs("m/a", "pass", "m/c", "no-tests"), pkgs("m/a", "pass", "m/b", "pass", "m/c", "pass"),
			schema.StatusPassed, schema.StatusPassed, schema.VerdictDiffer, "package m/c no-tests vs pass"},
		{"a test missing from a package the selection ran is a differ",
			with(pkgs("m/a", "pass"), "m/a", "TestX", "pass"), with(with(pkgs("m/a", "pass"), "m/a", "TestX", "pass"), "m/a", "TestY", "pass"),
			schema.StatusPassed, schema.StatusPassed, schema.VerdictDiffer, "m/a.TestY ran only in the full run"},
		{"a package only in the selection is a differ",
			pkgs("m/a", "pass", "m/z", "pass"), pkgs("m/a", "pass"),
			schema.StatusPassed, schema.StatusPassed, schema.VerdictDiffer, "package m/z ran only in the selection"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			selected := shadow.Side{Steps: []schema.StepRun{rec("test#01", "test", c.selSt, 1)}, Tests: map[string]compare.Group{"test": c.sel}}
			full := shadow.Side{Steps: []schema.StepRun{rec("test#01", "test", c.fullSt, 1), rec("test#02", "test", schema.StatusPassed, 1)}, Tests: map[string]compare.Group{"test": c.full}}
			got := verdicts(selected, full)["test"]
			if got.Verdict != c.verdict || !strings.Contains(got.Reason, c.reason) {
				t.Fatalf("%+v", got)
			}
		})
	}
	agree := shadow.Side{Steps: []schema.StepRun{rec("test#01", "test", schema.StatusPassed, 1)}, Tests: map[string]compare.Group{"test": with(pkgs("m/a", "pass"), "m/a", "TestX", "pass")}}
	fullRun := shadow.Side{Steps: []schema.StepRun{rec("test#01", "test", schema.StatusPassed, 1)}, Tests: map[string]compare.Group{"test": with(with(pkgs("m/a", "pass", "m/b", "pass"), "m/a", "TestX", "pass"), "m/b", "TestZ", "pass")}}
	if got := verdicts(agree, fullRun)["test"]; got.Verdict != schema.VerdictAgree {
		t.Fatalf("passing packages outside the selection agree: %+v", got)
	}
}

func TestAStepThatCannotBeComparedIsUnprovenAndNotDisputed(t *testing.T) {
	timedOut := rec("lint", "", schema.StatusTimedOut, 1)
	stopped := rec("test#02", "test", schema.StatusSkipped, 0)
	stopped.Stopped = true
	selected := shadow.Side{Steps: []schema.StepRun{rec("lint", "", schema.StatusPassed, 1), rec("test#01", "test", schema.StatusPassed, 1)}, Tests: map[string]compare.Group{"test": pkgs("m/a", "pass")}}
	full := shadow.Side{Steps: []schema.StepRun{timedOut, rec("test#01", "test", schema.StatusPassed, 1), stopped}, Tests: map[string]compare.Group{"test": pkgs("m/a", "pass")}}
	got := shadow.Compare(sel, selected, full)
	for _, s := range got {
		if s.Verdict != schema.VerdictUnproven || !strings.Contains(s.Reason, "not comparable") {
			t.Fatalf("%+v", s)
		}
	}
	if d := shadow.Disputed(got); len(d) != 0 {
		t.Fatalf("an unproven step is not rerun as a disagreement: %v", d)
	}
	missing := shadow.Side{Steps: []schema.StepRun{rec("test#01", "test", schema.StatusPassed, 1)}, Tests: map[string]compare.Group{"test": {Missing: []string{"test#01"}}}}
	if got := verdicts(missing, full)["test"]; got.Verdict != schema.VerdictUnproven || !strings.Contains(got.Reason, "test#01 left no test results in the selection") {
		t.Fatalf("%+v", got)
	}
}

func TestAFailedCompletenessCheckInTheSelectionIsADiffer(t *testing.T) {
	check := rec("test#check", "test", schema.StatusFailed, 0)
	check.Reason = "missing m/b"
	selected := shadow.Side{Steps: []schema.StepRun{rec("test#01", "test", schema.StatusPassed, 1), check}, Tests: map[string]compare.Group{"test": pkgs("m/a", "pass")}}
	full := shadow.Side{Steps: []schema.StepRun{rec("test#01", "test", schema.StatusPassed, 1)}, Tests: map[string]compare.Group{"test": pkgs("m/a", "pass")}}
	got := verdicts(selected, full)["test"]
	if got.Verdict != schema.VerdictDiffer || !strings.Contains(got.Reason, "test#check: missing m/b") {
		t.Fatalf("%+v", got)
	}
}

func TestAStepWithAnotherExitCodeIsADiffer(t *testing.T) {
	a, b := rec("lint", "", schema.StatusFailed, 1), rec("lint", "", schema.StatusFailed, 1)
	a.ExitCode, b.ExitCode = 1, 2
	got := shadow.Compare([]schema.StepSelection{{ID: "lint", Decision: schema.DecisionAffected}}, shadow.Side{Steps: []schema.StepRun{a}}, shadow.Side{Steps: []schema.StepRun{b}})
	if got[0].Verdict != schema.VerdictDiffer || !strings.Contains(got[0].Reason, "exit 1 in the selection, 2 in the full run") {
		t.Fatalf("%+v", got)
	}
}

func TestAgreementsCountOncePerTreeAndChange(t *testing.T) {
	tree := func(commit, tree string, v string) schema.ShadowEntry {
		e := entry("check", commit, map[string]string{"lint": v})
		e.Tree, e.ChangedHash = tree, "sha256:same"
		return e
	}
	entries := []schema.ShadowEntry{
		tree("c1", "t1", schema.VerdictAgree),
		tree("c1", "t2", schema.VerdictAgree),
		tree("c2", "t2", schema.VerdictAgree),
		tree("c3", "t3", schema.VerdictUnproven),
		tree("c4", "", schema.VerdictAgree),
		tree("c4", "", schema.VerdictAgree),
	}
	got := shadow.Standings(entries, "check")[0]
	if got.Streak != 3 || got.Agreements != 3 || got.Misses != 0 || got.Total != 6 {
		t.Fatalf("t1, t2 and commit c4 count once each; an amended commit of the same tree and an unproven line count nothing: %+v", got)
	}
}

func TestAnotherSelectorStartsFromNoStreak(t *testing.T) {
	var entries []schema.ShadowEntry
	for _, c := range []string{"c1", "c2", "c3"} {
		entries = append(entries, entry("check", c, map[string]string{"test": schema.VerdictAgree}))
	}
	covered := entry("check", "c4", map[string]string{"test": schema.VerdictAgree})
	covered.Steps[0].Selector = "playwright-coverage"
	entries = append(entries, covered)

	got := shadow.Standings(entries, "check")[0]
	if got.Streak != 1 || got.Selector != "playwright-coverage" || got.Agreements != 4 {
		t.Fatalf("the streak of the old selector must not carry over: %+v", got)
	}
	if s := shadow.StreaksOf(entries, "check", map[string]string{"test": "playwright-coverage"})["test"]; s != 1 {
		t.Fatalf("streak under the current selector %d, want 1", s)
	}
	if s := shadow.StreaksOf(entries[:3], "check", map[string]string{"test": "playwright-coverage"})["test"]; s != 0 {
		t.Fatalf("a step whose ledger lines belong to another selector has streak %d, want 0", s)
	}
	if s := shadow.StreaksOf(entries[:3], "check", map[string]string{"test": ""})["test"]; s != 3 {
		t.Fatalf("a legacy selector keeps its history: %d", s)
	}
}

func TestCompareCarriesTheSelectorOfTheDecision(t *testing.T) {
	got := shadow.Compare([]schema.StepSelection{{ID: "e2e", Decision: schema.DecisionNarrowed, Selector: "playwright-coverage"}}, shadow.Side{}, shadow.Side{})
	if got[0].Selector != "playwright-coverage" {
		t.Fatalf("%+v", got[0])
	}
}
