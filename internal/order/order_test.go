package order_test

import (
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/order"
	"github.com/versatile-sh/vtc/internal/runrec"
	"github.com/versatile-sh/vtc/port"
)

func run(gate string, failedSteps []string, failedPackages ...string) runrec.Record {
	r := runrec.Record{Gate: gate, Kind: runrec.KindRun}
	for _, id := range failedSteps {
		r.Steps = append(r.Steps, runrec.Step{ID: id, Status: "failed"})
	}
	r.Steps = append(r.Steps, runrec.Step{ID: "lint", Status: "passed"})
	for _, p := range failedPackages {
		r.Packages = append(r.Packages, runrec.Unit{Name: p, Outcome: "fail"})
	}
	r.Packages = append(r.Packages, runrec.Unit{Name: "m/ok", Outcome: "pass"})
	return r
}

func shard(id, parent, command string) port.Step {
	return port.Step{ID: id, SplitOf: parent, Run: []string{command}}
}

func ranked(h order.History, steps []port.Step) []string {
	out := slices.Clone(steps)
	slices.SortStableFunc(out, func(a, b port.Step) int { return h.Score(b) - h.Score(a) })
	ids := make([]string, len(out))
	for i, s := range out {
		ids[i] = s.ID
	}
	return ids
}

func TestScoreIsTheSameForTheSameHistory(t *testing.T) {
	records := []runrec.Record{run("check", []string{"unit"}, "m/b"), run("check", nil, "m/c"), run("check", []string{"e2e"})}
	steps := []port.Step{shard("unit#01", "unit", "go test m/a"), shard("unit#02", "unit", "go test m/b m/z"), shard("unit#03", "unit", "go test m/c"), {ID: "e2e", Run: []string{"make e2e"}}, {ID: "lint", Run: []string{"lint"}}}
	first := ranked(order.FromRecords(records, "check"), steps)
	for range 50 {
		if got := ranked(order.FromRecords(records, "check"), steps); !slices.Equal(got, first) {
			t.Fatalf("the order changed with the same history: %v then %v", first, got)
		}
	}
	want := []string{"unit#02", "unit#03", "unit#01", "e2e", "lint"}
	if !slices.Equal(first, want) {
		t.Fatalf("order %v, want %v", first, want)
	}
}

func TestANewerFailureOutweighsAnOlderOne(t *testing.T) {
	records := []runrec.Record{run("check", []string{"new"}), run("check", []string{"old"})}
	h := order.FromRecords(records, "check")
	if h.Score(port.Step{ID: "new"}) <= h.Score(port.Step{ID: "old"}) || h.Score(port.Step{ID: "old"}) <= 0 {
		t.Fatalf("new %d old %d", h.Score(port.Step{ID: "new"}), h.Score(port.Step{ID: "old"}))
	}
}

func TestOnlyTheRecentRunsOfTheGateCount(t *testing.T) {
	records := []runrec.Record{run("other", []string{"x"}), {Gate: "check", Kind: runrec.KindShard, Steps: []runrec.Step{{ID: "y", Status: "failed"}}}}
	for range order.Window {
		records = append(records, run("check", nil))
	}
	records = append(records, run("check", []string{"ancient"}))
	h := order.FromRecords(records, "check")
	for _, id := range []string{"x", "y", "ancient"} {
		if got := h.Score(port.Step{ID: id}); got != 0 {
			t.Errorf("%s scores %d: another gate, a CI shard or a run past the window counts", id, got)
		}
	}
	if !h.Empty() {
		t.Error("nothing failed inside the window, so the history is empty")
	}
}

func TestAShardNamingAFailedPackageOutranksTheOthers(t *testing.T) {
	h := order.FromRecords([]runrec.Record{run("check", nil, "example.com/m/b")}, "check")
	if h.Empty() {
		t.Fatal("empty")
	}
	quoted := shard("t#02", "t", "go test -run '^(TestA)$' 'example.com/m/b'")
	plain := shard("t#01", "t", "go test example.com/m/a")
	if h.Score(quoted) <= h.Score(plain) {
		t.Fatalf("quoted %d plain %d", h.Score(quoted), h.Score(plain))
	}
	twice := shard("t#03", "t", "go test example.com/m/b example.com/m/b")
	if h.Score(twice) != h.Score(quoted) {
		t.Fatalf("a package named twice counts once: %d vs %d", h.Score(twice), h.Score(quoted))
	}
}

func TestEveryShardOfAFailedStepOutranksAnotherStep(t *testing.T) {
	h := order.FromRecords([]runrec.Record{run("check", []string{"unit"})}, "check")
	if h.Score(shard("unit#07", "unit", "go test m/q")) <= h.Score(port.Step{ID: "docs"}) {
		t.Fatal("a shard takes the weight of its step")
	}
}
