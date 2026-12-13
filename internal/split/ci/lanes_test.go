package ci_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/split/gotest"
)

func heavyNames() []string {
	out := make([]string, 8)
	for i := range out {
		out[i] = fmt.Sprintf("Test%c", 'A'+i)
	}
	return out
}

func heavyPlan(t *testing.T, testMS int64, shards int) ci.Plan {
	t.Helper()
	names := heavyNames()
	ms := map[string]int64{"m/a": 100, "m/b": 100, "m/c": 100}
	for _, name := range names {
		ms["m/heavy "+name] = testMS
	}
	if testMS < 1000 {
		names = names[:2]
		ms = map[string]int64{"m/a": 50, "m/b": 50, "m/c": 50}
		for _, name := range names {
			ms["m/heavy "+name] = testMS
		}
	}
	in := ci.Input{Task: "test", Identity: identity, Shards: shards, CutTests: true,
		Overhead: 300 * time.Millisecond,
		Packages: []string{"m/heavy", "m/a", "m/b", "m/c"},
		Declared: decl(map[string][]string{"m/heavy": names}),
		Times:    times(t, ms)}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func commandsOf(lanes []ci.Lane, flags string) []string {
	var out []string
	for _, lane := range lanes {
		for _, inv := range lane.Invocations {
			out = append(out, inv.Command(flags))
		}
	}
	return out
}

func predictedMS(p ci.Plan, units []string) int64 {
	var sum int64
	pkgs := map[string]struct{}{}
	for _, u := range units {
		pkg, test, isTest := strings.Cut(u, " ")
		pkgs[pkg] = struct{}{}
		if !isTest {
			sum += p.EstimatesMS[pkg]
			continue
		}
		if ms, ok := p.EstimatesMS[u]; ok {
			sum += ms
			continue
		}
		sum += p.TestEstimatesMS[pkg][test]
	}
	return sum + p.OverheadMS*int64(len(pkgs))
}

func laneUnits(lanes []ci.Lane) []string {
	var out []string
	for _, lane := range lanes {
		out = append(out, lane.Units()...)
	}
	return out
}

func TestLanes(t *testing.T) {
	flags := "-count=1"
	p := heavyPlan(t, 1000, 1)
	kept := heavyPlan(t, 200, 1)
	even, err := ci.Build(input(t, nil, 2))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		plan    ci.Plan
		shard   int
		workers int
		procs   int
		check   func(t *testing.T, p ci.Plan, lanes []ci.Lane)
	}{
		{
			name: "workers 1 matches invocations", plan: p, workers: 1, procs: 8,
			check: func(t *testing.T, p ci.Plan, lanes []ci.Lane) {
				t.Helper()
				invs, err := p.Invocations(0)
				if err != nil {
					t.Fatal(err)
				}
				if len(lanes) != 1 || !slices.Equal(commandsOf(lanes, flags), commandsOf([]ci.Lane{{Invocations: invs}}, flags)) {
					t.Fatalf("lanes %v, invocations %v", commandsOf(lanes, flags), commandsOf([]ci.Lane{{Invocations: invs}}, flags))
				}
			},
		},
		{
			name: "no cut one invocation same procs", plan: kept, workers: 4, procs: 4,
			check: func(t *testing.T, p ci.Plan, lanes []ci.Lane) {
				t.Helper()
				invs, err := p.Invocations(0)
				if err != nil {
					t.Fatal(err)
				}
				if len(invs) != 1 || !slices.Equal(commandsOf(lanes, flags), commandsOf([]ci.Lane{{Invocations: invs}}, flags)) {
					t.Fatalf("got %v, want today's %v", commandsOf(lanes, flags), commandsOf([]ci.Lane{{Invocations: invs}}, flags))
				}
			},
		},
		{
			name: "no cut one invocation adds p when workers differ from procs", plan: kept, workers: 4, procs: 8,
			check: func(t *testing.T, p ci.Plan, lanes []ci.Lane) {
				t.Helper()
				invs, err := p.Invocations(0)
				if err != nil {
					t.Fatal(err)
				}
				got := commandsOf(lanes, flags)
				bare := slices.Clone(invs)
				bare[0].P = 0
				if len(lanes) != 1 || len(lanes[0].Invocations) != 1 || lanes[0].Invocations[0].P != 4 {
					t.Fatalf("lanes %+v", lanes)
				}
				if !slices.Equal(got, []string{lanes[0].Invocations[0].Command(flags)}) || !strings.Contains(got[0], "-p 4") {
					t.Fatalf("command %v", got)
				}
				if lanes[0].Invocations[0].Command(flags) == bare[0].Command(flags) {
					t.Fatal("workers different from procs left the command unchanged")
				}
			},
		},
		{
			name: "heavy package is cut across lanes", plan: p, workers: 4, procs: 4,
			check: func(t *testing.T, p ci.Plan, lanes []ci.Lane) {
				t.Helper()
				if len(lanes) < 2 {
					t.Fatalf("lanes %d, want the package cut", len(lanes))
				}
				var heavy int
				var slow int64
				for _, lane := range lanes {
					n := 0
					for _, u := range lane.Units() {
						if strings.HasPrefix(u, "m/heavy ") {
							n++
							heavy++
						}
					}
					if n > 2 {
						t.Fatalf("lane %v holds %d heavy tests", lane.Units(), n)
					}
					slow = max(slow, predictedMS(p, lane.Units()))
					for _, inv := range lane.Invocations {
						if inv.Run == "" {
							if inv.P != 1 || !slices.IsSorted(inv.Packages) {
								t.Fatalf("whole invocation %+v", inv)
							}
							continue
						}
						if inv.P != 0 || !slices.Equal(inv.Tests, slices.Sorted(slices.Values(inv.Tests))) || inv.Run != gotest.RunPattern(inv.Tests) {
							t.Fatalf("subset invocation %+v", inv)
						}
					}
				}
				if heavy != 8 {
					t.Fatalf("heavy tests %d, want 8", heavy)
				}
				noCut := p.EstimatesMS["m/heavy"] + p.OverheadMS
				if noCut-slow <= p.OverheadMS {
					t.Fatalf("predicted makespan %d, no-cut %d, overhead %d", slow, noCut, p.OverheadMS)
				}
			},
		},
		{
			name: "cut that saves no more than the overhead stays whole", plan: kept, workers: 4, procs: 4,
			check: func(t *testing.T, p ci.Plan, lanes []ci.Lane) {
				t.Helper()
				units := laneUnits(lanes)
				if slices.Contains(units, "m/heavy TestA") || !slices.Contains(units, "m/heavy") {
					t.Fatalf("units %v", units)
				}
			},
		},
		{
			name: "even plan stays one lane", plan: even, workers: 4, procs: 1,
			check: func(t *testing.T, p ci.Plan, lanes []ci.Lane) {
				t.Helper()
				invs, err := p.Invocations(0)
				if err != nil {
					t.Fatal(err)
				}
				if !p.Even || !slices.Equal(commandsOf(lanes, flags), commandsOf([]ci.Lane{{Invocations: invs}}, flags)) {
					t.Fatalf("even %v commands %v", p.Even, commandsOf(lanes, flags))
				}
			},
		},
		{
			name: "user p flag suppresses the lane p", plan: kept, workers: 4, procs: 1,
			check: func(t *testing.T, p ci.Plan, lanes []ci.Lane) {
				t.Helper()
				inv := lanes[0].Invocations[0]
				if inv.P != 4 {
					t.Fatalf("P %d, want 4", inv.P)
				}
				for _, user := range []string{"-count=1 -p 2", "-count=1 -p=3"} {
					got := inv.Command(user)
					if strings.Contains(got, "-p 4") || strings.Count(got, "-p") != 1 {
						t.Fatalf("flags %q command %s", user, got)
					}
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lanes, err := c.plan.Lanes(c.shard, c.workers, c.procs)
			if err != nil {
				t.Fatal(err)
			}
			c.check(t, c.plan, lanes)
			again, err := c.plan.Lanes(c.shard, c.workers, c.procs)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(lanes, again) {
				t.Fatalf("two calls differ\n%+v\n%+v", lanes, again)
			}
		})
	}
}

func TestLanesKeepsAPlanCutSubsetInsideItsOwnTests(t *testing.T) {
	names := []string{"TestA", "TestB", "TestC", "TestD"}
	ms := map[string]int64{"m/a": 40, "m/b": 40, "m/c": 40}
	for _, name := range names {
		ms["m/slow "+name] = 1000
	}
	in := ci.Input{Task: "test", Identity: identity, Shards: 2, CutTests: true,
		Overhead: 300 * time.Millisecond,
		Packages: []string{"m/slow", "m/a", "m/b", "m/c"},
		Declared: decl(map[string][]string{"m/slow": names}),
		Times:    times(t, ms)}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Cut, []string{"m/slow"}) {
		t.Fatalf("cut %v, want [m/slow]", p.Cut)
	}
	var seen bool
	for _, s := range p.Shards {
		var want []string
		for _, u := range s.Units {
			if strings.HasPrefix(u, "m/slow ") {
				want = append(want, strings.TrimPrefix(u, "m/slow "))
			}
		}
		if len(want) == 0 || len(want) == len(names) {
			continue
		}
		seen = true
		lanes, err := p.Lanes(s.Index, 4, 4)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, lane := range lanes {
			for _, inv := range lane.Invocations {
				if slices.Contains(inv.Packages, "m/slow") && inv.Run == "" {
					t.Fatalf("shard %d ran m/slow as the whole package: %+v", s.Index, lanes)
				}
				if len(inv.Packages) == 1 && inv.Packages[0] == "m/slow" {
					got = append(got, inv.Tests...)
				}
			}
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("shard %d tests %v, lanes have %v", s.Index, want, got)
		}
	}
	if !seen {
		t.Fatalf("no shard holds a proper subset of m/slow: %+v", p.Shards)
	}
}

func processesOf(lanes []ci.Lane, pkg string) int {
	var n int
	for _, lane := range lanes {
		for _, inv := range lane.Invocations {
			if slices.Contains(inv.Packages, pkg) {
				n++
			}
		}
	}
	return n
}

func TestLanesNeverRunAPackageWithTestMainInTwoProcesses(t *testing.T) {
	whole := heavyPlan(t, 1000, 1)
	whole.TestMain = []string{"m/heavy"}
	lanes, err := whole.Lanes(0, 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	if n := processesOf(lanes, "m/heavy"); n != 1 || !slices.Contains(laneUnits(lanes), "m/heavy") {
		t.Fatalf("m/heavy has a TestMain and runs in %d processes: %v", n, commandsOf(lanes, "-count=1"))
	}
	if err := covered(whole, 0, lanes); err != nil {
		t.Fatal(err)
	}

	names := []string{"TestA", "TestB", "TestC", "TestD", "TestE", "TestF"}
	ms := map[string]int64{"m/a": 40, "m/b": 40, "m/c": 40}
	for _, name := range names {
		ms["m/slow "+name] = 1000
	}
	in := ci.Input{Task: "test", Identity: identity, Shards: 2, CutTests: true,
		Overhead: 300 * time.Millisecond,
		Packages: []string{"m/slow", "m/a", "m/b", "m/c"},
		Declared: map[string]ci.Declared{"m/slow": {Tests: names, TestMain: true}},
		Times:    times(t, ms)}
	cut, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cut.Cut, []string{"m/slow"}) {
		t.Fatalf("cut %v, want m/slow cut across shards", cut.Cut)
	}
	for _, s := range cut.Shards {
		lanes, err := cut.Lanes(s.Index, 4, 4)
		if err != nil {
			t.Fatal(err)
		}
		if n := processesOf(lanes, "m/slow"); n > 1 {
			t.Fatalf("shard %d runs m/slow, which has a TestMain, in %d processes: %v", s.Index, n, commandsOf(lanes, "-count=1"))
		}
		if err := covered(cut, s.Index, lanes); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLanesPacksSeveralInvocations(t *testing.T) {
	names := []string{"TestA", "TestB", "TestC"}
	ms := map[string]int64{"m/a": 80, "m/b": 80, "m/c": 80}
	for _, name := range names {
		ms["m/slow "+name] = 900
	}
	in := ci.Input{Task: "test", Identity: identity, Shards: 3, CutTests: true,
		Overhead: 300 * time.Millisecond,
		Packages: []string{"m/slow", "m/a", "m/b", "m/c"},
		Declared: decl(map[string][]string{"m/slow": names}),
		Times:    times(t, ms)}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range p.Shards {
		invs, err := p.Invocations(s.Index)
		if err != nil {
			t.Fatal(err)
		}
		if len(invs) < 2 {
			continue
		}
		found = true
		lanes, err := p.Lanes(s.Index, 4, 4)
		if err != nil {
			t.Fatal(err)
		}
		if len(lanes) < 2 {
			t.Fatalf("shard %d invocations %d stayed in %d lanes", s.Index, len(invs), len(lanes))
		}
		if err := covered(p, s.Index, lanes); err != nil {
			t.Fatal(err)
		}
		break
	}
	if !found {
		t.Fatalf("no shard has several invocations: %+v", p.Shards)
	}
}

func TestLanesRejectsTooFewWorkers(t *testing.T) {
	p := heavyPlan(t, 1000, 1)
	_, err := p.Lanes(0, 0, 1)
	if !errors.Is(err, ci.ErrInvalid) {
		t.Fatalf("Lanes = %v, want ErrInvalid", err)
	}
}

func TestLanesCoverEveryShardUnitOnce(t *testing.T) {
	r := rand.New(rand.NewPCG(86, 1))
	for trial := range 12 {
		n := 2 + r.IntN(4)
		pkgs := make([]string, n)
		declared := map[string][]string{}
		ms := map[string]int64{}
		for i := range n {
			pkg := fmt.Sprintf("m/p%02d", i)
			pkgs[i] = pkg
			nTests := r.IntN(5)
			if nTests == 0 {
				ms[pkg] = 1 + int64(r.IntN(2000))
				continue
			}
			tests := make([]string, nTests)
			for j := range nTests {
				tests[j] = fmt.Sprintf("Test%02d", j)
				ms[pkg+" "+tests[j]] = 1 + int64(r.IntN(2000))
			}
			declared[pkg] = tests
		}
		id := identity
		if r.IntN(5) == 0 {
			id.Flags = "-count=1 -run Test"
		}
		in := ci.Input{Task: "test", Identity: id, Packages: pkgs, Declared: decl(declared),
			CutTests: r.IntN(2) == 0, Times: times(t, ms), Shards: 1 + r.IntN(n),
			Overhead: time.Duration(50+r.IntN(400)) * time.Millisecond}
		p, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		workers := 1 + r.IntN(5)
		procs := 1 + r.IntN(6)
		for shard := range p.Shards {
			lanes, err := p.Lanes(shard, workers, procs)
			if err != nil {
				t.Fatalf("trial %d shard %d: %v", trial, shard, err)
			}
			again, err := p.Lanes(shard, workers, procs)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(lanes, again) {
				t.Fatalf("trial %d shard %d is not deterministic", trial, shard)
			}
			if err := covered(p, shard, lanes); err != nil {
				t.Fatalf("trial %d: %v", trial, err)
			}
			if workers == 1 {
				invs, err := p.Invocations(shard)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(commandsOf(lanes, "-count=1"), commandsOf([]ci.Lane{{Invocations: invs}}, "-count=1")) {
					t.Fatalf("trial %d workers 1 changed the command", trial)
				}
			}
		}
	}
	even, err := ci.Build(input(t, nil, 3))
	if err != nil {
		t.Fatal(err)
	}
	for shard := range even.Shards {
		lanes, err := even.Lanes(shard, 4, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := covered(even, shard, lanes); err != nil {
			t.Fatal(err)
		}
	}
}

func covered(p ci.Plan, shard int, lanes []ci.Lane) error {
	got := map[string]int{}
	for _, lane := range lanes {
		for _, u := range lane.Units() {
			got[u]++
		}
	}
	used := map[string]bool{}
	for _, u := range p.Shards[shard].Units {
		pkg, _, isTest := strings.Cut(u, " ")
		if isTest {
			if got[u] != 1 {
				return fmt.Errorf("unit %q is in %d lanes", u, got[u])
			}
			used[u] = true
			continue
		}
		if got[pkg] == 1 {
			for k := range got {
				if strings.HasPrefix(k, pkg+" ") {
					return fmt.Errorf("package %s is both whole and cut", pkg)
				}
			}
			used[pkg] = true
			continue
		}
		for _, test := range p.Listing.Tests[pkg] {
			id := pkg + " " + test
			if got[id] != 1 {
				return fmt.Errorf("package %s missing %s in %v", pkg, test, got)
			}
			used[id] = true
		}
	}
	for u := range got {
		if !used[u] {
			return fmt.Errorf("lane unit %q is outside shard %d (%v)", u, shard, p.Shards[shard].Units)
		}
	}
	return nil
}
