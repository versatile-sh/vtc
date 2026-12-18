package insight

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Finding kinds, each with the class of fix it points to.
const (
	KindSlowTests      = "slow-tests"
	KindDominantTest   = "dominant-test"
	KindSetupHeavy     = "setup-heavy"
	KindSerialPackage  = "serial-package"
	KindWaitBound      = "wait-bound"
	KindShardImbalance = "shard-imbalance"
	KindRegression     = "regression"
	KindFlaky          = "flaky"
)

var fixes = map[string]string{
	KindSlowTests:      "a few tests dominate the test time: profile them first (vtc profile) and cut their work",
	KindDominantTest:   "one test dominates its package: split it into parallel subtests or cut it by case",
	KindSetupHeavy:     "heavy TestMain or global setup: build the fixture once and share it, or move setup into the tests that need it",
	KindSerialPackage:  "serial tests that could call t.Parallel: mark the independent ones parallel",
	KindWaitBound:      "sleep-bound or I/O-bound: replace sleeps with signals or a fake clock, and keep network and disk out of unit tests",
	KindShardImbalance: "one unit dominates a shard: split it by test so the planner can spread it",
	KindRegression:     "the test got slower than its history: find the change that slowed it and revert or fix that work",
	KindFlaky:          "flaky test: remove its dependence on order, time or shared state",
	KindRegexpCompile:  "a regular expression is compiled on every call: compile it once into a package-level variable",
	KindEncodeFormat:   "encoding or formatting dominates: decode once, and build strings with strconv or a reused buffer instead of fmt",
	KindGCHeavy:        "garbage collection dominates: cut allocations at the site named, reuse buffers or preallocate",
	KindSpin:           "goroutines spin or contend: bound the workers and block on channels or a condition instead of polling",
	KindSleepBound:     "time.Sleep or waits dominate: wait on a signal, poll with a short backoff, or fake the clock",
	KindIgnoresShort:   "a long test that ignores -short: skip it under testing.Short() so quick runs stay quick",
}

const (
	minSamples         = 3
	regressionFloorMS  = 200
	regressionRatio    = 0.5
	slowTestsCount     = 3
	slowTestsShare     = 0.3
	slowTestsFloorMS   = 10_000
	dominantShare      = 0.5
	packageFloorMS     = 2_000
	setupFloorMS       = 1_000
	setupShare         = 0.5
	serialMinTests     = 4
	serialShare        = 0.9
	waitFloorMS        = 5_000
	waitCPURatio       = 0.15
	imbalanceRatio     = 1.5
	imbalanceFloorMS   = 5_000
	imbalanceUnitShare = 0.5
)

// Finding is one bottleneck: what it is, the metrics that show it, the time at stake and the class of fix.
type Finding struct {
	Kind     string           `json:"kind"`
	Subject  string           `json:"subject"`
	ImpactMS int64            `json:"impact_ms"`
	Detail   string           `json:"detail"`
	Fix      string           `json:"fix"`
	Evidence map[string]int64 `json:"evidence"`
}

func newFinding(kind, subject string, impact int64, detail string, evidence map[string]int64) Finding {
	return Finding{Kind: kind, Subject: subject, ImpactMS: impact, Detail: detail, Fix: fixes[kind], Evidence: evidence}
}

func findings(r Report, u unitSet) []Finding {
	out := []Finding{}
	if n := min(slowTestsCount, len(u.tests)); n > 0 && r.Run.TestMS >= slowTestsFloorMS {
		var sum int64
		names := make([]string, n)
		for i, t := range u.tests[:n] {
			sum += t.MS
			names[i] = t.Name
		}
		if s := share(sum, r.Run.TestMS); s >= slowTestsShare {
			out = append(out, newFinding(KindSlowTests, strings.Join(names, ", "), sum,
				fmt.Sprintf("%d slow tests take %.0f%% of the test time", n, s*100), map[string]int64{"tests_ms": sum, "test_ms": r.Run.TestMS}))
		}
	}
	for _, p := range u.packages {
		if p.MS < packageFloorMS {
			continue
		}
		tests := u.byPkg[p.Name]
		if len(tests) > 0 && float64(tests[0].MS) >= dominantShare*float64(p.MS) && len(tests) > 1 {
			t := tests[0]
			out = append(out, newFinding(KindDominantTest, t.Name, t.MS,
				fmt.Sprintf("%s takes %.0f%% of %s", t.Name, share(t.MS, p.MS)*100, p.Name), map[string]int64{"test_ms": t.MS, "package_ms": p.MS, "tests": int64(p.Tests)}))
		}
		if p.SetupMS >= setupFloorMS && float64(p.SetupMS) >= setupShare*float64(p.MS) {
			out = append(out, newFinding(KindSetupHeavy, p.Name, p.SetupMS,
				fmt.Sprintf("%s spends %s outside its tests (%.0f%% of its time)", p.Name, dur(p.SetupMS), share(p.SetupMS, p.MS)*100), map[string]int64{"setup_ms": p.SetupMS, "package_ms": p.MS, "test_ms": p.TestMS}))
		}
		if p.Tests >= serialMinTests && float64(p.TestMS) >= serialShare*float64(p.MS) && len(tests) > 0 && float64(tests[0].MS) < dominantShare*float64(p.MS) {
			saved := p.TestMS - tests[0].MS
			out = append(out, newFinding(KindSerialPackage, p.Name, saved,
				fmt.Sprintf("%s runs %d tests one after another: their times add up to its whole time", p.Name, p.Tests), map[string]int64{"package_ms": p.MS, "test_ms": p.TestMS, "tests": int64(p.Tests), "longest_test_ms": tests[0].MS}))
		}
	}
	for _, s := range r.Run.Steps {
		if s.WallMS >= waitFloorMS && float64(s.CPUMS) < waitCPURatio*float64(s.WallMS) {
			out = append(out, newFinding(KindWaitBound, s.ID, s.WallMS-s.CPUMS,
				fmt.Sprintf("step %s waited: %s of CPU in %s of wall", s.ID, dur(s.CPUMS), dur(s.WallMS)), map[string]int64{"wall_ms": s.WallMS, "cpu_ms": s.CPUMS}))
		}
	}
	for _, b := range r.Shards {
		if b.Imbalance < imbalanceRatio || b.MaxMS < imbalanceFloorMS {
			continue
		}
		f := newFinding(KindShardImbalance, b.Step, b.MaxMS-b.MeanMS,
			fmt.Sprintf("shard %s took %s against a mean of %s", b.Slowest, dur(b.MaxMS), dur(b.MeanMS)), map[string]int64{"max_ms": b.MaxMS, "mean_ms": b.MeanMS, "shards": int64(b.Shards), "top_unit_ms": b.TopUnitMS})
		if float64(b.TopUnitMS) < imbalanceUnitShare*float64(b.MaxMS) {
			f.Fix = "the shards drift from their recorded times: run the gate again so the times refresh, and look for a test whose time varies"
		} else {
			f.Detail += fmt.Sprintf("; %s alone took %s", b.TopUnit, dur(b.TopUnitMS))
		}
		out = append(out, f)
	}
	for _, g := range r.Regressions {
		out = append(out, newFinding(KindRegression, g.Name, g.MS-g.P75MS,
			fmt.Sprintf("%s took %s against %s over its last %d runs", g.Name, dur(g.MS), dur(g.P75MS), g.Samples), map[string]int64{"ms": g.MS, "p75_ms": g.P75MS, "samples": int64(g.Samples)}))
	}
	for _, f := range r.Flaky {
		out = append(out, newFinding(KindFlaky, f.Name, 0,
			fmt.Sprintf("%s failed %d of %d runs", f.Name, f.Failed, f.Runs), map[string]int64{"failed": int64(f.Failed), "runs": int64(f.Runs)}))
	}
	sortFindings(out)
	return out
}

func sortFindings(out []Finding) {
	slices.SortStableFunc(out, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(b.ImpactMS, a.ImpactMS), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Subject, b.Subject))
	})
}

func dur(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	if d >= time.Minute {
		return d.Round(time.Second).String()
	}
	return d.Round(10 * time.Millisecond).String()
}

// FixFor returns the class of fix a finding of kind points to, or "" for a kind with none.
func FixFor(kind string) string {
	return fixes[kind]
}
