package ci_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func TestAnUncuttableSlowestUnitDoesNotStopTheBalanceOfTheOthers(t *testing.T) {
	ms := map[string]int64{"m/big": 1000000, "m/b": 60000, "m/c": 60000}
	names := map[string][]string{"m/big": {"TestOne", "TestTwo"}, "m/a": nil, "m/b": {"TestB"}, "m/c": {"TestC"}}
	var a []string
	for i := range 10 {
		n := fmt.Sprintf("TestA%d", i)
		a = append(a, n)
		ms["m/a "+n] = 40000
	}
	names["m/a"] = a
	in := ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Shards: 4, CutTests: true,
		Overhead: 300 * time.Millisecond, Packages: []string{"m/big", "m/a", "m/b", "m/c"}, Declared: decl(names), Times: times(t, ms)}
	in.Declared["m/big"] = ci.Declared{Tests: names["m/big"], TestMain: true}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(p.Cut, "m/a") {
		t.Fatalf("cut %v: m/a stays whole although cutting it balances the three shards that are not the slowest unit", p.Cut)
	}
	var rest []int64
	for _, s := range p.Shards {
		if !slices.Contains(s.Units, "m/big") {
			rest = append(rest, s.EstimateMS)
		}
	}
	if m := slices.Max(rest); m > 300000 {
		t.Fatalf("the shards beside the slowest unit reach %d ms, want about 240000 balanced", m)
	}
}
