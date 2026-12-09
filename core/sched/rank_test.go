package sched_test

import (
	"slices"
	"testing"

	"github.com/versatile-sh/shinsoku/core/sched"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func startedIDs(r *recorder) []string {
	var ids []string
	for _, e := range r.events {
		if e.kind == "start" {
			ids = append(ids, e.id)
		}
	}
	return ids
}

func rankOf(scores map[string]int) func(port.Step) int {
	return func(s port.Step) int { return scores[s.ID] }
}

func gateOf(ids ...string) port.Gate {
	g := port.Gate{Name: "check"}
	for _, id := range ids {
		g.Steps = append(g.Steps, step(id))
	}
	return g
}

func TestRankStartsTheHigherRankFirstAndKeepsPlanOrderForTies(t *testing.T) {
	for name, budget := range map[string]sched.Budget{"in order": {}, "budgeted": {CPUs: 1}} {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{}
			s := sched.Scheduler{Now: clock(), Run: outcomes(nil), Observer: rec}
			res := s.Execute(t.Context(), gateOf("a", "b", "c", "d", "e"), sched.Options{Jobs: 1, Budget: budget, Rank: rankOf(map[string]int{"d": 5, "c": 5, "b": 1})})
			if got, want := startedIDs(rec), []string{"c", "d", "b", "a", "e"}; !slices.Equal(got, want) {
				t.Fatalf("started %v, want %v", got, want)
			}
			if res.Status != schema.StatusPassed || len(res.Steps) != 5 {
				t.Fatalf("%+v", res)
			}
		})
	}
}

func TestRankNeverStartsAStepBeforeItsNeeds(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b", "a"), step("c")}}
	rec := &recorder{}
	s := sched.Scheduler{Now: clock(), Run: outcomes(nil), Observer: rec}
	s.Execute(t.Context(), g, sched.Options{Jobs: 1, Rank: rankOf(map[string]int{"b": 9})})
	if got, want := startedIDs(rec), []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Fatalf("started %v, want %v", got, want)
	}
}

func TestRankChangesOnlyTheOrderNotTheOutcomes(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b"), step("c", "b"), step("d")}}
	results := map[string]port.Outcome{"b": failed(1)}
	plain := sched.Scheduler{Now: clock(), Run: outcomes(results)}.Execute(t.Context(), g, sched.Options{Jobs: 2})
	ranked := sched.Scheduler{Now: clock(), Run: outcomes(results)}.Execute(t.Context(), g, sched.Options{Jobs: 2, Rank: rankOf(map[string]int{"d": 3, "b": 2})})
	if a, b := statuses(plain), statuses(ranked); len(a) != len(b) || !equalStatuses(a, b) {
		t.Fatalf("plan order %v, ranked %v", a, b)
	}
	for i := range plain.Steps {
		if plain.Steps[i].ID != ranked.Steps[i].ID {
			t.Fatalf("the report order changed: %v", ranked.Steps)
		}
	}
}

func equalStatuses(a, b map[string]schema.Status) bool {
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestSerialRunIgnoresRank(t *testing.T) {
	rec := &recorder{}
	s := sched.Scheduler{Now: clock(), Run: outcomes(nil), Observer: rec}
	s.Execute(t.Context(), gateOf("a", "b", "c"), sched.Options{Jobs: 4, Serial: true, Rank: rankOf(map[string]int{"c": 9})})
	if got, want := startedIDs(rec), []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Fatalf("serial started %v, want %v", got, want)
	}
}

func TestFirstFailureNamesTheEarliestFailureAndMovesEarlierWithRank(t *testing.T) {
	results := map[string]port.Outcome{"e": failed(1)}
	run := func(rank func(port.Step) int) *schema.Failure {
		res := sched.Scheduler{Now: clock(), Run: outcomes(results)}.Execute(t.Context(), gateOf("a", "b", "c", "d", "e"), sched.Options{Jobs: 1, Rank: rank})
		return res.FirstFailure
	}
	late, early := run(nil), run(rankOf(map[string]int{"e": 1}))
	if late == nil || early == nil || late.ID != "e" || early.ID != "e" {
		t.Fatalf("late %+v early %+v", late, early)
	}
	if early.AtMS >= late.AtMS {
		t.Fatalf("with the failing step ranked first it fails at %dms, in plan order at %dms", early.AtMS, late.AtMS)
	}
}

func TestFirstFailureIsAbsentWhenNothingFailed(t *testing.T) {
	res := sched.Scheduler{Now: clock(), Run: outcomes(nil)}.Execute(t.Context(), gateOf("a", "b"), sched.Options{Jobs: 2})
	if res.FirstFailure != nil {
		t.Fatalf("%+v", res.FirstFailure)
	}
	skipped := sched.Scheduler{Now: clock(), Run: outcomes(map[string]port.Outcome{"a": failed(1)})}.Execute(t.Context(),
		port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b", "a")}}, sched.Options{Jobs: 1})
	if skipped.FirstFailure == nil || skipped.FirstFailure.ID != "a" {
		t.Fatalf("a skipped step is not a failure: %+v", skipped.FirstFailure)
	}
}
