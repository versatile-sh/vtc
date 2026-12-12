package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

type selUnit struct {
	ID    string   `json:"id"`
	Tests []string `json:"tests,omitempty"`
}

func selectionDoc(t *testing.T, dir string, edit func(m map[string]any), units ...selUnit) string {
	t.Helper()
	doc := map[string]any{"schema": "vtc.selection/1", "task": "test", "splitter": "gotest", "head": headSHA(t, dir), "base": headSHA(t, dir),
		"all": false, "units": units, "selector": map[string]string{"name": "fake", "version": "1.2.3"},
		"proof": map[string]string{"ref": "proof.json", "digest": "sha256:00"}}
	if units == nil {
		doc["units"] = []selUnit{}
	}
	if edit != nil {
		edit(doc)
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".shinsoku", "selection.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func selectedCycle(t *testing.T, env app.Env, selection string) result {
	t.Helper()
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", strconv.Itoa(changeShards), "--select-from", selection)
	shards := ciShardDirs(changeShards)
	for i := range shards {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
	}
	return mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, shards...)...)
}

func selectionRepo(t *testing.T) (string, app.Env) {
	t.Helper()
	dir := changeRepo(t, true)
	return dir, newEnv(t, dir)
}

func TestCIPlanSelectFromPlansOnlyTheSelectedPackages(t *testing.T) {
	dir, env := selectionRepo(t)
	sel := selectionDoc(t, dir, nil, selUnit{ID: chg + "beta"}, selUnit{ID: chg + "gamma"})

	check := selectedCycle(t, env, sel)

	plan := readPlan(t, dir)
	if got := slices.Sorted(slices.Values(planUnits(plan))); !slices.Equal(got, []string{chg + "beta", chg + "gamma"}) {
		t.Fatalf("units = %v", got)
	}
	if plan.Selection == nil || plan.Selection.Selected != 2 || plan.Selection.Listed != 5 || plan.Selection.Unselected.Count != 3 {
		t.Fatalf("selection block = %+v", plan.Selection)
	}
	if plan.Selection.Selector.Name != "fake" || plan.Selection.Proof.Ref != "proof.json" {
		t.Fatalf("selector and proof not copied: %+v", plan.Selection)
	}
	if !strings.Contains(check.stdout, "narrowed: 2 of 5 units by fake 1.2.3") || !strings.Contains(check.stdout, "proof proof.json") {
		t.Fatalf("check names no narrowing:\n%s", check.stdout)
	}
	if !strings.Contains(check.stdout, "PASS") {
		t.Fatalf("check did not pass:\n%s", check.stdout)
	}
}

func TestCIPlanSelectFromAllPlansTheFullListingAndRecordsWhoDecided(t *testing.T) {
	dir, env := selectionRepo(t)
	sel := selectionDoc(t, dir, func(m map[string]any) { m["all"] = true })

	selectedCycle(t, env, sel)

	plan := readPlan(t, dir)
	if len(plan.Listing.Packages) != 5 || plan.Selection == nil || !plan.Selection.All || plan.Selection.Unselected.Count != 0 {
		t.Fatalf("plan = %+v", plan.Selection)
	}
}

func TestCIPlanSelectFromTestsRunOnlyThoseTests(t *testing.T) {
	dir, env := selectionRepo(t)
	sel := selectionDoc(t, dir, nil, selUnit{ID: chg + "alpha", Tests: []string{"TestA1", "TestA2"}})

	selectedCycle(t, env, sel)

	plan := readPlan(t, dir)
	if got := slices.Sorted(slices.Values(planUnits(plan))); !slices.Equal(got, []string{chg + "alpha TestA1", chg + "alpha TestA2"}) {
		t.Fatalf("units = %v", got)
	}
	if plan.Selection.Unselected.Count != 4+3 {
		t.Fatalf("unselected = %d, want 4 packages and 3 tests", plan.Selection.Unselected.Count)
	}
}

func TestCIPlanSelectFromEmptySelectionIsNothingSelectedNeverPassed(t *testing.T) {
	dir, env := selectionRepo(t)
	sel := selectionDoc(t, dir, nil)

	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2", "--select-from", sel)
	for i := range 2 {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
	}
	check := mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json", "--json"}, ciShardDirs(2)...)...)

	if !readPlan(t, dir).Selection.Empty {
		t.Fatal("the plan does not say it is empty")
	}
	var doc struct{ Verdict, Summary string }
	if err := json.Unmarshal([]byte(check.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Verdict != "nothing-selected" || !strings.HasPrefix(doc.Summary, "NOTHING SELECTED") {
		t.Fatalf("verdict = %+v", doc)
	}
}

func TestCIPlanSelectFromReadsStandardInput(t *testing.T) {
	dir, env := selectionRepo(t)
	sel := selectionDoc(t, dir, nil, selUnit{ID: chg + "delta"})
	data, err := os.ReadFile(sel)
	if err != nil {
		t.Fatal(err)
	}
	env.Stdin = strings.NewReader(string(data))

	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2", "--select-from", "-")

	if got := planUnits(readPlan(t, dir)); !slices.Equal(got, []string{chg + "delta"}) {
		t.Fatalf("units = %v", got)
	}
}

func TestCIPlanSelectFromRefusesWhatItCannotFollow(t *testing.T) {
	cases := []struct {
		name    string
		edit    func(m map[string]any)
		units   []selUnit
		message string
	}{
		{"a unit outside the listing", nil, []selUnit{{ID: chg + "nowhere"}}, "nowhere"},
		{"a test the package does not declare", nil, []selUnit{{ID: chg + "beta", Tests: []string{"TestNope"}}}, "TestNope"},
		{"another commit", func(m map[string]any) { m["head"] = strings.Repeat("a", 40) }, []selUnit{{ID: chg + "beta"}}, "another commit"},
		{"another task", func(m map[string]any) { m["task"] = "lint" }, []selUnit{{ID: chg + "beta"}}, "task"},
		{"another splitter", func(m map[string]any) { m["splitter"] = "jest" }, []selUnit{{ID: chg + "beta"}}, "splitter"},
		{"an unknown major version", func(m map[string]any) { m["schema"] = "vtc.selection/2" }, nil, "major version"},
		{"an unknown field", func(m map[string]any) { m["surprise"] = true }, nil, "surprise"},
		{"a repeated unit", nil, []selUnit{{ID: chg + "beta"}, {ID: chg + "beta"}}, "twice"},
		{"all together with units", func(m map[string]any) { m["all"] = true }, []selUnit{{ID: chg + "beta"}}, "units must be empty"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, env := selectionRepo(t)
			sel := selectionDoc(t, dir, c.edit, c.units...)
			r := mustCLI(t, env, app.ExitUsage, "plan", "test", "--shards", "2", "--select-from", sel)
			if !strings.Contains(r.stderr, c.message) {
				t.Fatalf("stderr does not say %q:\n%s", c.message, r.stderr)
			}
			if _, err := os.Stat(filepath.Join(dir, ".shinsoku", "plan.json")); err == nil {
				t.Fatal("a refused selection wrote a plan")
			}
		})
	}
}

func TestCIPlanSelectFromRefusesAffectedAsASecondSelection(t *testing.T) {
	dir, env := selectionRepo(t)
	sel := selectionDoc(t, dir, nil, selUnit{ID: chg + "beta"})
	mustCLI(t, env, app.ExitUsage, "plan", "test", "--shards", "2", "--select-from", sel, "--affected")
}

func TestCICheckRefusesRecordsMadeUnderAnotherSelection(t *testing.T) {
	dir, env := selectionRepo(t)
	selectedCycle(t, env, selectionDoc(t, dir, nil, selUnit{ID: chg + "beta"}))
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", strconv.Itoa(changeShards), "--select-from", selectionDoc(t, dir, nil, selUnit{ID: chg + "gamma"}))

	r := mustCLI(t, env, app.ExitFail, append([]string{"check", ".shinsoku/plan.json"}, ciShardDirs(changeShards)...)...)

	if !strings.Contains(r.stdout, "another plan") {
		t.Fatalf("check does not name the other plan:\n%s", r.stdout)
	}
}
