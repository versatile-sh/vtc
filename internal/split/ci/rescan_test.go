package ci_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func TestTwoNearlyEquallyLongPackagesAreBothCutWhenCuttingEitherAloneGainsNothing(t *testing.T) {
	ms := map[string]int64{}
	names := map[string][]string{}
	pkgs := []string{"m/a", "m/b"}
	for i := range 10 {
		for _, pkg := range []string{"m/a", "m/b"} {
			name := fmt.Sprintf("Test%02d", i)
			names[pkg] = append(names[pkg], name)
			ms[pkg+" "+name] = 4000
		}
	}
	ms["m/a Test00"] = 4300
	for i := range 20 {
		pkg := fmt.Sprintf("m/s%02d", i)
		pkgs = append(pkgs, pkg)
		names[pkg] = []string{"TestS"}
		ms[pkg+" TestS"] = 2000
	}
	in := ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: pkgs, Declared: decl(names), CutTests: true, Times: times(t, ms), Shards: 8}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Cut, []string{"m/a", "m/b"}) {
		t.Fatalf("cut %v, want m/a and m/b: cutting one leaves the other as the slowest, so only both together lower it", p.Cut)
	}
	in.CutTests = false
	whole, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.PredictedMS*2 > whole.PredictedMS {
		t.Errorf("predicted slowest shard %dms, want under half of the %dms of whole packages", p.PredictedMS, whole.PredictedMS)
	}
}
