package plan_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/core/plan"
	"github.com/versatile-sh/vtc/port"
)

func step(id string, needs ...string) port.Step {
	return port.Step{ID: id, Run: []string{"true"}, Needs: needs}
}

func TestValidateRejectsBrokenGates(t *testing.T) {
	tests := []struct {
		name  string
		steps []port.Step
		want  []string
	}{
		{"no steps", nil, []string{`gate "check"`, "has no steps", "fix:"}},
		{"duplicate id", []port.Step{step("a"), step("a")}, []string{`step "a"`, "defined twice"}},
		{"unknown need", []port.Step{step("a", "zz")}, []string{`step "a"`, `needs "zz"`, "use one of: a"}},
		{"self need", []port.Step{step("a", "a")}, []string{`step "a"`, "needs itself"}},
		{"cycle", []port.Step{step("a", "c"), step("b", "a"), step("c", "b")}, []string{"cycle", "a -> c -> b -> a"}},
		{"empty run", []port.Step{{ID: "a"}}, []string{`step "a"`, "nothing to run"}},
		{"blank command", []port.Step{{ID: "a", Run: []string{" "}}}, []string{"empty command"}},
		{"bad id", []port.Step{{ID: "../x", Run: []string{"true"}}}, []string{"invalid id"}},
		{"slash id", []port.Step{{ID: "a/b", Run: []string{"true"}}}, []string{"invalid id"}},
		{"empty lock", []port.Step{{ID: "a", Run: []string{"true"}, Locks: []string{""}}}, []string{"empty lock"}},
		{"negative timeout", []port.Step{{ID: "a", Run: []string{"true"}, Timeout: -1}}, []string{"negative timeout"}},
		{"dir escapes", []port.Step{{ID: "a", Run: []string{"true"}, Dir: "../up"}}, []string{"outside the project"}},
		{"absolute dir", []port.Step{{ID: "a", Run: []string{"true"}, Dir: "/etc"}}, []string{"outside the project"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := plan.Validate(port.Gate{Name: "check", Steps: tt.steps})
			if err == nil {
				t.Fatal("Validate accepted a broken gate")
			}
			if !errors.Is(err, port.ErrInvalid) {
				t.Errorf("error %v is not ErrInvalid", err)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

func TestValidateAcceptsTaskStyleIDs(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("docs:check"), step("lint_v2.fast", "docs:check")}}
	if err := plan.Validate(g); err != nil {
		t.Fatal(err)
	}
}

func ids(steps []port.Step) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.ID
	}
	return out
}

func TestWavesGroupByDeepestNeed(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("tools"), step("lint", "tools"), step("docs"), step("test", "tools"), step("report", "lint", "docs")}}
	waves := plan.Waves(g)
	got := make([][]string, len(waves))
	for i, w := range waves {
		got[i] = ids(w.Steps)
	}
	want := [][]string{{"tools", "docs"}, {"lint", "test"}, {"report"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("waves %v, want %v", got, want)
	}
}

func TestOrderKeepsFileOrderUnlessANeedComesLater(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b", "d"), step("c"), step("d")}}
	got := ids(plan.Order(g))
	want := []string{"a", "c", "d", "b"}
	if !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}

func TestSelectPullsTransitiveNeeds(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("tools"), step("gen", "tools"), step("lint", "gen"), step("docs")}}
	sel, err := plan.Select(g, []string{"lint"})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(sel.Steps); !slices.Equal(got, []string{"tools", "gen", "lint"}) {
		t.Fatalf("selected %v", got)
	}
	if _, err := plan.Select(g, []string{"nope"}); !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestSelectKeepsWhatTheGateSaysBesideItsSteps(t *testing.T) {
	g := port.Gate{Name: "check", Always: []string{"tools/**"}, Trust: 7, Steps: []port.Step{{ID: "a", Run: []string{"true"}}, {ID: "b", Run: []string{"true"}, Needs: []string{"a"}}}}
	out, err := plan.Select(g, []string{"b"})
	if err != nil || out.Trust != 7 || len(out.Always) != 1 || len(out.Steps) != 2 {
		t.Fatalf("%v %+v", err, out)
	}
}
