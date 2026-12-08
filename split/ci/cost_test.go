package ci_test

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/split/ci"
	"github.com/versatile-sh/shinsoku/timing"
)

func runsOf(p ci.Plan) int64 {
	var n int64
	for _, s := range p.Shards {
		pkgs := map[string]bool{}
		for _, u := range s.Units {
			pkg, _, _ := strings.Cut(u, " ")
			pkgs[pkg] = true
		}
		n += int64(len(pkgs))
	}
	return n
}

func compileBound(t *testing.T, overhead time.Duration) ci.Input {
	t.Helper()
	ms := map[string]int64{"m/root": 730, "m/rootest": 3}
	var names []string
	for j := range 40 {
		name := fmt.Sprintf("TestMW%02d", j)
		names = append(names, name)
		ms["m/mw "+name] = 30
	}
	return ci.Input{Task: "test", Identity: identity, Shards: 4, CutTests: true, Overhead: overhead,
		Packages: []string{"m/root", "m/rootest", "m/mw"}, Declared: decl(map[string][]string{"m/mw": names}), Times: times(t, ms)}
}

func TestBuildKeepsAPackageWholeWhenItsCompileCostsMoreThanTheCutSaves(t *testing.T) {
	p, err := ci.Build(compileBound(t, 23139*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Cut) != 0 || runsOf(p) != 3 {
		t.Fatalf("cut %v in %d go test runs: a cut saving 1.2s of tests costs another 23s compile, want 3 whole packages", p.Cut, runsOf(p))
	}
	cheap, err := ci.Build(compileBound(t, 20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if len(cheap.Cut) != 1 || cheap.PredictedMS >= 1220 {
		t.Fatalf("cut %v predicts %dms: with a 20ms compile, cutting m/mw's 1.2s below its whole 1220ms pays", cheap.Cut, cheap.PredictedMS)
	}
}

func TestBuildCutsAPackageOfKEqualTestsOnlyWhenItsTimeExceedsKOverheads(t *testing.T) {
	const o = 500
	for _, k := range []int{2, 3, 4, 8} {
		for _, c := range []struct {
			each int64
			cut  bool
		}{{o, false}, {o + 1, true}} {
			ms := map[string]int64{}
			var names []string
			for j := range k {
				name := fmt.Sprintf("Test%02d", j)
				names = append(names, name)
				ms["m/p "+name] = c.each
			}
			p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Shards: k, CutTests: true, Overhead: o * time.Millisecond,
				Packages: []string{"m/p"}, Declared: decl(map[string][]string{"m/p": names}), Times: times(t, ms)})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(p.Cut) == 1; got != c.cut {
				t.Fatalf("k=%d, T=%dms, k·o=%dms: cut %v, want cut only when T > k·o", k, c.each*int64(k), int64(k)*o, p.Cut)
			}
		}
	}
}

func TestBuildCutsOnlyWhenTheWallGainBeatsTheAddedCompile(t *testing.T) {
	for seed := range 1500 {
		r := rand.New(rand.NewPCG(uint64(seed), 99))
		k := 2 + r.IntN(7)
		ms := map[string]int64{}
		d := map[string]ci.Declared{}
		var pkgs []string
		for i := range 1 + r.IntN(6) {
			pkg := fmt.Sprintf("m/p%02d", i)
			pkgs = append(pkgs, pkg)
			var names []string
			var sum int64
			for j := range 1 + r.IntN(12) {
				name := fmt.Sprintf("Test%02d", j)
				names = append(names, name)
				v := int64(1 + r.IntN(4000))
				ms[pkg+" "+name] = v
				sum += v
			}
			ms[pkg] = sum
			d[pkg] = ci.Declared{Tests: names}
		}
		tf := times(t, ms)
		over := int64(10 + r.IntN(5000))
		tf.Overhead = []timing.Sample{{Milliseconds: over, At: time.Unix(1, 0).UTC(), Pass: true}}
		in := ci.Input{Task: "test", Identity: identity, Packages: pkgs, Declared: d, Times: tf, Shards: k, CutTests: true}
		cut, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		in.CutTests = false
		whole, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(cut.Cut) == 0 {
			if cut.PredictedMS != whole.PredictedMS {
				t.Fatalf("seed %d: no cut predicts %dms, the uncut plan %dms", seed, cut.PredictedMS, whole.PredictedMS)
			}
			continue
		}
		if gain, extra := whole.PredictedMS-cut.PredictedMS, over*(runsOf(cut)-runsOf(whole)); gain <= extra {
			t.Fatalf("seed %d: cut %v saves %dms of wall for %dms more compile", seed, cut.Cut, gain, extra)
		}
	}
}
