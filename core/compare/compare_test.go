package compare_test

import (
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/core/compare"
	"github.com/versatile-sh/vtc/schema"
)

func run(name string, steps ...schema.StepRun) schema.Report {
	return schema.Report{Name: name, Gate: "check", Status: schema.StatusPassed, Git: &schema.Git{Head: "abc", Tree: "t1"}, Inputs: "i1", Steps: steps}
}

func passed(id string) schema.StepRun {
	return schema.StepRun{ID: id, Run: []string{"make " + id}, Status: schema.StatusPassed}
}

func TestRunsVerdictPerStep(t *testing.T) {
	changed := passed("b")
	changed.Run = []string{"make other"}
	failing := passed("c")
	failing.Status, failing.ExitCode = schema.StatusFailed, 2
	exit := passed("d")
	exit.ExitCode = 3
	a := run("serial", passed("a"), passed("b"), passed("c"), passed("d"), passed("e"))
	b := run("parallel", passed("a"), changed, failing, exit, passed("f"))
	c := compare.Runs(a, b, compare.Tests{})
	want := map[string]string{"a": "", "b": "commands differ", "c": "status passed vs failed", "d": "exit code 0 vs 3", "e": "only in serial", "f": "only in parallel"}
	if len(c.Rows) != len(want) {
		t.Fatalf("rows %+v", c.Rows)
	}
	for _, r := range c.Rows {
		if r.Reason != want[r.ID] || r.Same != (want[r.ID] == "") {
			t.Errorf("%s: same %v reason %q, want %q", r.ID, r.Same, r.Reason, want[r.ID])
		}
	}
	if compare.Same(c) {
		t.Fatal("Same is true with differences")
	}
	if !compare.Same(compare.Runs(a, a, compare.Tests{})) {
		t.Fatal("a run differs from itself")
	}
}

func TestRunsNeedTheSameInputsAndAFinishedRun(t *testing.T) {
	other := run("parallel", passed("a"))
	other.Inputs = "i2"
	unrecorded := run("parallel", passed("a"))
	unrecorded.Inputs = ""
	running := run("parallel", passed("a"))
	running.Status = ""
	for want, b := range map[string]schema.Report{
		"another toolchain or environment": other,
		"did not record its toolchain":     unrecorded,
		"run parallel did not finish":      running,
	} {
		t.Run(want, func(t *testing.T) {
			c := compare.Runs(run("serial", passed("a")), b, compare.Tests{})
			if compare.Same(c) || c.Rows[0].ID != "run" || !strings.Contains(c.Rows[0].Reason, want) {
				t.Fatalf("rows %+v, want a run DIFF saying %q", c.Rows, want)
			}
		})
	}
}
