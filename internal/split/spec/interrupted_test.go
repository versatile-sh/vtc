package spec_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

const (
	toldStart = `{"version":"16.6.0","browser":{"name":"electron","version":"150"},"include":["cypress/e2e/*.cy.js"],"exclude":[],"specs":["cypress/e2e/a.cy.js","cypress/e2e/b.cy.js","cypress/e2e/c.cy.js"]}` + "\n"
	toldEnd   = `","started_at":"2026-12-22T10:00:00.000Z","ended_at":"2026-12-22T10:00:01.500Z","duration":1500,"failures":0,"error":"","tests":[{"title":["t"],"state":"passed","duration":9,"attempts":["passed"]}]}}` + "\n"
	toldRun   = `{"run":{"spec":"cypress/e2e/`
	toldA     = toldRun + "a.cy.js" + toldEnd
	toldB     = toldRun + "b.cy.js" + toldEnd
	toldC     = toldRun + "c.cy.js" + toldEnd
)

func TestAnInterruptedShardKeepsWhatCypressToldOfEachSpec(t *testing.T) {
	planned := []string{"cypress/e2e/a.cy.js", "cypress/e2e/b.cy.js", "cypress/e2e/c.cy.js"}
	for name, c := range map[string]struct {
		events, reason, problem string
		ran                     int
	}{
		"before Cypress started":        {reason: "was cancelled"},
		"before its first spec ended":   {events: toldStart, reason: "was cancelled"},
		"in the middle":                 {events: toldStart + toldA + toldB, ran: 2, reason: "was cancelled"},
		"while a line was written":      {events: toldStart + toldA + toldB[:80], ran: 1, reason: "was cancelled"},
		"after max-failures stopped it": {events: toldStart + toldA + `{"stopped":1}` + "\n", ran: 1, reason: "stopped after 1 failed spec, as max-failures says"},
		"when every spec had ended":     {events: toldStart + toldA + toldB + toldC, ran: 3},
		"a spec that it was not given":  {events: toldStart + toldA + strings.Replace(toldB, "b.cy.js", "z.cy.js", 1), ran: 2, reason: "was cancelled", problem: "ran cypress/e2e/z.cy.js, which it was not given (fix: "},
		"a state that vtc cannot read":  {events: toldStart + strings.Replace(toldA, `"state":"passed"`, `"state":"new"`, 1), problem: `ended in the unknown state "new" (fix: `},
	} {
		dir, results := t.TempDir(), t.TempDir()
		for _, p := range planned {
			write(t, dir, map[string]string{p: ""})
		}
		if c.events != "" {
			write(t, results, map[string]string{"events": c.events})
		}
		got, err := parse(t, spec.Cypress, map[string][]string{"files": {"cypress/e2e/*.cy.js"}}).Interrupted(dir, results, t.TempDir(), spec.Cancelled(planned))
		if err != nil || len(got.Specs) != c.ran || got.Failed() != (c.reason+c.problem != "") {
			t.Fatalf("%s: got %+v, %v", name, got, err)
		}
		if all := strings.Join(got.Problems, "\n"); (c.problem == "") != (all == "") || !strings.Contains(all, c.problem) {
			t.Errorf("%s: problems %q, want %q", name, all, c.problem)
		}
		if c.ran > 0 && (*got.Specs[0].MS != 1500 || got.RunnerVersion != "16.6.0" || got.Browser.Name != "electron" || len(got.Pattern.Include) != 1) {
			t.Errorf("%s: what ended is told as in a whole run: %+v", name, got)
		}
		if c.reason == "" {
			if got.NotRun != nil {
				t.Errorf("%s: nothing was left to run, got %+v", name, got.NotRun)
			}
			continue
		}
		left := slices.DeleteFunc(slices.Clone(planned), func(p string) bool { return slices.Contains(got.Paths(), p) })
		if got.NotRun == nil || got.NotRun.Reason != c.reason || !slices.Equal(got.NotRun.Specs, left) {
			t.Errorf("%s: want %q for %q, got %+v", name, c.reason, left, got.NotRun)
		}
	}
}

func TestTheFilesOfAnInterruptedCommandProveNothing(t *testing.T) {
	planned, results := []string{"a.py", "b.py"}, t.TempDir()
	write(t, results, map[string]string{"junit.xml": `<testsuite><testcase classname="a" name="t"/><testcase classname="b" name="t"><skipped/></testcase></testsuite>`})
	got, err := parse(t, spec.Name, generic(nil)).Interrupted(t.TempDir(), results, t.TempDir(), spec.OutOfTime(time.Minute, planned))
	if err != nil || len(got.Specs) != 0 || len(got.Problems) != 0 || got.NotRun == nil || !slices.Equal(got.NotRun.Specs, planned) || got.NotRun.Reason != "ran out of its timeout of 1m0s" || got.Runner != spec.Name {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestAResultsFolderThatIsGoneHoldsNoJUnitFile(t *testing.T) {
	got, err := parse(t, spec.Name, generic(nil)).Collect(t.TempDir(), filepath.Join(t.TempDir(), "gone"), t.TempDir(), []string{"a.py"}, []string{"a.py"})
	if err != nil || len(got.Problems) != 1 || !strings.HasPrefix(got.Problems[0], "the command wrote no JUnit file (fix: ") {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestASpecThatEndsAfterTheCancelIsNotTold(t *testing.T) {
	for _, tool := range []string{"node", "sh"} {
		if _, err := exec.LookPath(tool); err != nil || testing.Short() {
			t.Skipf("%s is not on PATH, or short mode: skipping the Cypress driver", tool)
		}
	}
	planned := []string{"cypress/e2e/pass.cy.js", "cypress/e2e/retry.cy.js"}
	raw, err := os.ReadFile(filepath.Join("testdata", "cypress", "green.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir, results, record := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, dir, map[string]string{"node_modules/cypress/index.js": standIn, "node_modules/cypress/config.js": standInConfig, "recorded.json": string(raw),
		"cypress.config.js": "module.exports = { e2e: {} }", planned[0]: "", planned[1]: ""})
	o := parse(t, spec.Cypress, map[string][]string{"files": {"cypress/e2e/*.cy.js"}, "args": {"--browser", "it's"}})
	line, err := o.StartCommand(results, planned)
	if err != nil {
		t.Fatal(err)
	}
	progress := filepath.Join(dir, "progress")
	cmd := exec.CommandContext(t.Context(), "sh", "-c", line)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, os.Stderr, os.Stderr
	cmd.Env = append(os.Environ(), "VTC_RESULTS="+filepath.Join(record, "results.json"), spec.ProgressEnv+"="+progress, "STAND_IN_STOPS_IN="+planned[1])
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); !strings.Contains(textOf(progress), `"`+planned[1]+`","status":"running"`); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not start: %s", planned[1], textOf(progress))
		}
	}
	if err := o.Cancel(results); err != nil {
		t.Fatal(err)
	}
	write(t, dir, map[string]string{"go": ""})
	_ = cmd.Wait()
	got, err := o.Interrupted(dir, results, record, spec.Cancelled(planned))
	if err != nil || len(got.Problems) != 0 || !slices.Equal(got.Paths(), planned[:1]) || got.NotRun == nil || !slices.Equal(got.NotRun.Specs, planned[1:]) {
		t.Errorf("got %+v, %v", got, err)
	}
	if told := textOf(progress); strings.Contains(told, `"failed"`) || strings.Count(told, "\n") != 3 {
		t.Errorf("a spec that a cancel stopped did not fail:\n%s", told)
	}
	if asked := linesOf[asked](t, filepath.Join(dir, "asked")); len(asked) != 1 || !slices.Equal(asked[0].Words, []string{"cypress", "run", "--browser", "it's"}) || asked[0].Spec != strings.Join(planned, ",") {
		t.Errorf("got %+v", asked)
	}
}

func textOf(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}
