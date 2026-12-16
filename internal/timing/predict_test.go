package timing_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/timing"
)

func history(t *testing.T, ms ...int64) timing.File {
	t.Helper()
	f := timing.File{Schema: timing.Schema}
	for i, v := range ms {
		run := timing.Run{At: time.Unix(int64(1000+i), 0), Units: []timing.Result{{Unit: "u", Milliseconds: v, Pass: true}}}
		if err := f.Record(run); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func predicted(t *testing.T, ms ...int64) int64 {
	t.Helper()
	d, ok := history(t, ms...).Predict("u")
	if !ok {
		t.Fatal("no prediction")
	}
	return d.Milliseconds()
}

func runsUntil(t *testing.T, base []int64, next, want int64) int {
	t.Helper()
	ms := slices.Clone(base)
	for runs := 1; runs <= 10; runs++ {
		ms = append(ms, next)
		if predicted(t, ms...) == want {
			return runs
		}
	}
	return -1
}

func TestPredictFollowsALargeChangeOnTheNextPlan(t *testing.T) {
	steady := []int64{100, 100, 100, 100, 100}
	if got := predicted(t, append(steady, 1000)...); got != 1000 {
		t.Fatalf("a 10x growth predicts %d on the next plan, want 1000", got)
	}
	if got := predicted(t, append(steady, 1000, 1000)...); got != 1000 {
		t.Fatalf("a confirmed 10x growth predicts %d, want 1000", got)
	}
	slow := []int64{1000, 1000, 1000, 1000, 1000}
	if got := predicted(t, append(slow, 100)...); got != 1000 {
		t.Fatalf("an unconfirmed 10x shrink predicts %d, want 1000: a drop waits for a second run", got)
	}
	if got := predicted(t, append(slow, 100, 100, 100)...); got != 1000 {
		t.Fatalf("a 10x shrink in 3 of the last 5 runs predicts %d, want 1000: a fall waits for the recent p75", got)
	}
	if got := predicted(t, append(slow, 100, 100, 100, 100)...); got != 100 {
		t.Fatalf("a 10x shrink in 4 of the last 5 runs predicts %d, want 100: the old level must be replaced, not smoothed", got)
	}
	if got := predicted(t, append(slow, 100, 100, 100, 100, 110)...); got < 100 || got > 110 {
		t.Fatalf("after a shrink the estimate is %d, want 100 to 110 from the new level only", got)
	}
}

func TestPredictIsMovedByOneNoisySampleForOnePlanOnly(t *testing.T) {
	for _, c := range []struct{ noise, next int64 }{{1000, 1000}, {10, 100}} {
		noise := c.noise
		t.Run(fmt.Sprint(noise), func(t *testing.T) {
			base := []int64{100, 100, 100, 100}
			if got := predicted(t, append(base, noise)...); got != c.next {
				t.Fatalf("the plan right after the outlier predicts %d, want %d", got, c.next)
			}
			for after := 1; after <= 4; after++ {
				ms := append(slices.Clone(base), noise)
				for range after {
					ms = append(ms, 100)
				}
				if got := predicted(t, ms...); got != 100 {
					t.Fatalf("%d runs after one outlier the estimate is %d, want 100", after, got)
				}
			}
		})
	}
}

func TestPredictFollowsSmallDriftUpWithinTwoRunsAndDownWithinFour(t *testing.T) {
	for _, c := range []struct {
		name      string
		from, to  int64
		wantRuns  int
		maxRuns   int
		samePrior int
	}{
		{"2.9x up", 100, 290, 2, 2, 5},
		{"2.9x down", 1000, 345, 4, 4, 5},
		{"1.5x up", 200, 300, 2, 2, 5},
		{"1.5x down", 300, 200, 4, 4, 5},
	} {
		t.Run(c.name, func(t *testing.T) {
			base := make([]int64, c.samePrior)
			for i := range base {
				base[i] = c.from
			}
			if got := runsUntil(t, base, c.to, c.to); got != c.wantRuns || got > c.maxRuns {
				t.Fatalf("drift from %d to %d is planned after %d runs, want %d (at most %d)", c.from, c.to, got, c.wantRuns, c.maxRuns)
			}
		})
	}
}

func TestPredictIgnoresJumpsUnderTheFloor(t *testing.T) {
	if got := predicted(t, 2, 2, 2, 2, 20); got != 2 {
		t.Fatalf("a 10x change of 18ms predicts %d, want 2: under the %v floor it is drift", got, timing.JumpFloor)
	}
}

func TestPruneDropsAUnitNoPlanListedInTheLastKeepPlans(t *testing.T) {
	for _, keep := range []int{0, 2} {
		want := keep
		if want == 0 {
			want = timing.DefaultKeepPlans
		}
		t.Run(fmt.Sprint(want), func(t *testing.T) {
			f := history(t, 100)
			u := f.Units["u"]
			u.Seen = 1
			f.Units["u"] = u
			for plans := 1; plans <= want+1; plans++ {
				g := f
				g.Units = map[string]timing.Unit{"u": u}
				g.Plans = plans
				gone := g.Prune(keep)
				if pruned := plans-1 >= want; pruned != slices.Equal(gone, []string{"u"}) {
					t.Fatalf("at plan %d, last listed at plan 1, keep %d: pruned %v", plans, want, gone)
				}
			}
		})
	}
	legacy := history(t, 100)
	if gone := legacy.Prune(1); gone != nil {
		t.Fatalf("a file with no plan generation lost %v", gone)
	}
}

func TestMergeKeepsTheLatestGenerationAndTheOverheadSamples(t *testing.T) {
	dir := t.TempDir()
	at := time.Unix(2000, 0).UTC()
	a := timing.File{Schema: timing.Schema, Plans: 3, Units: map[string]timing.Unit{"u": {Samples: []timing.Sample{{Milliseconds: 10, At: at, Pass: true}}, Seen: 3}, "listed": {Seen: 3}},
		Overhead: []timing.Sample{{Milliseconds: 200, At: at, Pass: true}}}
	b := timing.File{Schema: timing.Schema, Plans: 2, Units: map[string]timing.Unit{"u": {Samples: []timing.Sample{{Milliseconds: 12, At: at.Add(-time.Hour), Pass: true}}, Seen: 2}},
		Overhead: []timing.Sample{{Milliseconds: 400, At: at.Add(-time.Hour), Pass: true}, {Milliseconds: 200, At: at, Pass: true}}}
	pa, pb := dir+"/a.json", dir+"/b.json"
	if err := timing.Write(pa, a); err != nil {
		t.Fatal(err)
	}
	if err := timing.Write(pb, b); err != nil {
		t.Fatal(err)
	}
	m, err := timing.Merge(pa, pb)
	if err != nil {
		t.Fatal(err)
	}
	if m.Plans != 3 || m.Units["u"].Seen != 3 || len(m.Units["u"].Samples) != 2 || len(m.Overhead) != 2 {
		t.Fatalf("merged: plans %d seen %d samples %d overhead %v", m.Plans, m.Units["u"].Seen, len(m.Units["u"].Samples), m.Overhead)
	}
	if _, ok := m.Units["listed"]; ok {
		t.Fatal("a unit listed but never timed stays in the merged file")
	}
	if d, ok := m.PackageOverhead(); !ok || d != 400*time.Millisecond {
		t.Fatalf("overhead %v %v, want the p75 400ms", d, ok)
	}
}

func TestPredictNeverChasesTheWrongPhaseOfAnAlternatingUnit(t *testing.T) {
	var ms []int64
	for run := range 10 {
		v := int64(100)
		if run%2 == 1 {
			v = 1000
		}
		ms = append(ms, v)
		if run < 3 {
			continue
		}
		if got := predicted(t, ms...); got != 1000 {
			t.Fatalf("after runs %v the estimate is %d, want 1000: once it repeats, an alternating unit is planned at its slow phase", ms, got)
		}
	}
}

func TestPredictDropsALoneSpikeEvenOnAShortHistory(t *testing.T) {
	if got := predicted(t, 100, 100, 1000, 100); got != 100 {
		t.Fatalf("one spike between steady runs predicts %d, want 100", got)
	}
}

func TestPredictUnderPredictsNoMoreThanPlainP75OnAnyTwoLevelSequence(t *testing.T) {
	const runs = 16
	lo, hi := int64(300), int64(3000)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rule, plain := 0, 0
	for mask := range 1 << runs {
		f := timing.File{Schema: timing.Schema}
		var hist []int64
		for i := range runs {
			actual := lo
			if mask>>i&1 == 1 {
				actual = hi
			}
			if i >= 5 {
				d, _ := f.Predict("u")
				if d.Milliseconds()*2 < actual {
					rule++
				}
				last := slices.Sorted(slices.Values(hist[len(hist)-5:]))
				if last[3]*2 < actual {
					plain++
				}
			}
			if err := f.Record(timing.Run{At: t0.Add(time.Duration(i) * time.Hour), Units: []timing.Result{{Unit: "u", Milliseconds: actual, Pass: true}}}); err != nil {
				t.Fatal(err)
			}
			hist = append(hist, actual)
		}
	}
	t.Logf("under-predictions over 2x on all %d sequences: rule %d, plain p75 of the last 5 %d", 1<<runs, rule, plain)
	if rule > plain {
		t.Fatalf("the jump rule under-predicts %d times, plain p75 %d: it chases the wrong phase", rule, plain)
	}
}

func TestPredictTrustsANewestSampleThatDisagreesWildlyWithEveryOlderOne(t *testing.T) {
	if got := predicted(t, 2902000, 500); got != 500 {
		t.Fatalf("a stale 2902 s sample then 0.5 s predicts %d ms, want 500: one stale sample must not dominate", got)
	}
	if got := predicted(t, 2902000, 2800000, 2900000, 500); got != 500 {
		t.Fatalf("an older level of about 2900 s then 0.5 s predicts %d ms, want 500", got)
	}
	if got := predicted(t, 1000, 100); got != 1000 {
		t.Fatalf("a 10x drop predicts %d ms, want 1000: only a wild disagreement is trusted at once", got)
	}
	if got := predicted(t, 2902000, 500, 2800000); got != 2902000 {
		t.Fatalf("a rise after the drop predicts %d ms, want the high level", got)
	}
}
