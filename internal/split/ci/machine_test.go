package ci_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

func besideInput(t *testing.T, tests map[string][]int64, shards int, cpuShare float64) ci.Input {
	t.Helper()
	ms, names, pkgs := map[string]int64{}, map[string][]string{}, []string{}
	var sum int64
	for pkg, ds := range tests {
		pkgs = append(pkgs, pkg)
		for i, d := range ds {
			name := fmt.Sprintf("Test%c", 'A'+i)
			names[pkg] = append(names[pkg], name)
			ms[pkg+" "+name] = d
			ms[pkg] += d
			sum += d
		}
	}
	f := times(t, ms)
	f.Overhead = []timing.Sample{{Milliseconds: 200, At: time.Unix(100, 0).UTC(), Pass: true}}
	f.Machines = []timing.Machine{{Cores: 4, SideBySide: 8, TestsMS: sum, CPUMS: int64(float64(sum) * cpuShare), At: time.Unix(100, 0).UTC()}}
	return ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: pkgs, Declared: decl(names), CutTests: true, Beside: true, Times: f, Shards: shards}
}

func TestAPackageLongerThanTheMachinesNeedIsCutThoughItIsUnderAnEvenShareOfTheSum(t *testing.T) {
	tests := map[string][]int64{"m/long": {1400, 800, 1700, 1200, 1800}}
	for i := range 14 {
		tests[fmt.Sprintf("m/p%02d", i)] = []int64{900, 900}
	}
	in := besideInput(t, tests, 4, 0.1)
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Cut, []string{"m/long"}) || p.Places != 8 {
		t.Fatalf("cut %v with %v places, want m/long cut: a machine runs 8 packages side by side", p.Cut, p.Places)
	}
	if p.PredictedMS > 3500 {
		t.Errorf("predicted slowest shard %dms, want about the longest test and its package starts", p.PredictedMS)
	}
	in.Beside = false
	alone, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Times.Machines = nil
	before, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := alone.Bytes()
	b, _ := before.Bytes()
	if !bytes.Equal(a, b) || alone.Places != 0 {
		t.Error("a step that cannot run its commands side by side plans by the machines it recorded")
	}
	in.Beside, in.CutTests = true, false
	if whole, err := ci.Build(in); err != nil || len(whole.Cut) > 0 {
		t.Errorf("cut %v without tests: true (%v)", whole.Cut, err)
	}
}

func TestTestsThatComputeNeedTheirCoresSoTheSameTimesAreCutLess(t *testing.T) {
	tests := map[string][]int64{"m/long": {2000, 2000}}
	for i := range 16 {
		tests[fmt.Sprintf("m/p%02d", i)] = []int64{1500, 1500}
	}
	waiting, err := ci.Build(besideInput(t, tests, 2, 0.1))
	if err != nil {
		t.Fatal(err)
	}
	computing, err := ci.Build(besideInput(t, tests, 2, 1))
	if err != nil {
		t.Fatal(err)
	}
	if waiting.Places != 8 || computing.Places != 4 {
		t.Fatalf("places %v and %v, want 8 and 4", waiting.Places, computing.Places)
	}
	if len(computing.Cut) != 0 || computing.PredictedMS <= waiting.PredictedMS {
		t.Errorf("computing: cut %v, predicted %d; waiting: cut %v, predicted %d", computing.Cut, computing.PredictedMS, waiting.Cut, waiting.PredictedMS)
	}
}

func TestTwoEquallyLongPackagesAreCutTogether(t *testing.T) {
	p, err := ci.Build(besideInput(t, map[string][]int64{"m/x": {2000, 2000, 2000}, "m/y": {2000, 2000, 2000}, "m/z": {100}}, 3, 0.1))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Cut, []string{"m/x", "m/y"}) {
		t.Fatalf("cut %v, want both: cutting one leaves the other as the slowest", p.Cut)
	}
	if p.PredictedMS > 3000 {
		t.Errorf("predicted %dms", p.PredictedMS)
	}
}

func TestAPackageNamedInNoCutStaysWhole(t *testing.T) {
	in := besideInput(t, map[string][]int64{"m/x": {2000, 2000, 2000}, "m/y": {2000, 2000, 2000}, "m/z": {100}}, 3, 0.1)
	in.NoCut = []string{"m/x", "Test*"}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(p.Cut, "m/x") {
		t.Fatalf("cut %v, and m/x is in nocut", p.Cut)
	}
	in.NoCut = []string{"*/y", "m/x"}
	if p, err = ci.Build(in); err != nil || len(p.Cut) != 0 {
		t.Fatalf("cut %v, %v", p.Cut, err)
	}
}

func TestEveryUnitIsInOneShardAndTheSameInputGivesTheSamePlan(t *testing.T) {
	for seed := range uint64(60) {
		r := rand.New(rand.NewPCG(seed, 1))
		tests := map[string][]int64{}
		for i := range 1 + r.IntN(40) {
			ds := make([]int64, 1+r.IntN(6))
			for j := range ds {
				ds[j] = int64(r.IntN(1 << r.IntN(12)))
			}
			tests[fmt.Sprintf("m/p%02d", i)] = ds
		}
		in := besideInput(t, tests, 1+r.IntN(9), r.Float64()*1.5)
		p, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		data, err := p.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ci.ParsePlan(data); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		again, _ := ci.Build(in)
		if b, _ := again.Bytes(); !bytes.Equal(data, b) {
			t.Fatalf("seed %d: two plans of one input differ", seed)
		}
		for i := range p.Shards {
			seen := map[string]bool{}
			invs, err := p.Invocations(i)
			if err != nil {
				t.Fatal(err)
			}
			for _, inv := range invs {
				if key := strings.Join(inv.Packages, ","); inv.Run != "" && seen[key] {
					t.Fatalf("seed %d: shard %d starts %s twice", seed, i, key)
				} else if inv.Run != "" {
					seen[key] = true
				}
			}
		}
	}
}

func overlapping(pkgs int, seconds float64) []byte {
	var b strings.Builder
	start := time.Unix(50, 0).UTC()
	for i := range pkgs {
		fmt.Fprintf(&b, `{"Time":%q,"Action":"run","Package":"m/p%d","Test":"TestA"}`+"\n", start.Format(time.RFC3339Nano), i)
	}
	for i := range pkgs {
		end := start.Add(time.Duration(seconds * float64(time.Second))).Format(time.RFC3339Nano)
		fmt.Fprintf(&b, `{"Time":%q,"Action":"pass","Package":"m/p%d","Test":"TestA","Elapsed":%v}`+"\n", end, i, seconds)
		fmt.Fprintf(&b, `{"Time":%q,"Action":"pass","Package":"m/p%d","Elapsed":%v}`+"\n", end, i, seconds)
	}
	return []byte(b.String())
}

func TestPackagesThatOverlappedStillShowWhatBuildingThemCost(t *testing.T) {
	pkgs := []string{"m/p0", "m/p1", "m/p2", "m/p3"}
	p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: pkgs, Declared: decl(map[string][]string{}), Shards: 1})
	if err != nil {
		t.Fatal(err)
	}
	s, err := ci.ReadStream(overlapping(4, 2))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(200, 0).UTC()
	f, err := s.ShardTimes(p, 0, at, false, 6*time.Second, nil, ci.Host{Cores: 4, SideBySide: 8, CPU: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := f.PackageOverhead(); !ok || d != time.Second {
		t.Errorf("overhead %v, want 1s: 6s of wall, the four packages waited 2s at once", d)
	}
	want := timing.Machine{Cores: 4, SideBySide: 8, TestsMS: 8000, CPUMS: 1000, At: at, Gen: 1}
	if len(f.Machines) != 1 || f.Machines[0] != want {
		t.Errorf("machines %+v, want %+v", f.Machines, want)
	}
}
