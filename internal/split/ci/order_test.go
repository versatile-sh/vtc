package ci_test

import (
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func TestInvocationsStartTheLongestPackageFirst(t *testing.T) {
	p := ci.Plan{
		Shards:      []ci.Shard{{Index: 0, Units: []string{"m/a", "m/b", "m/c", "m/d", "m/e TestX"}}},
		EstimatesMS: map[string]int64{"m/a": 200, "m/b": 17000, "m/c": 200, "m/d": 900, "m/e TestX": 50000},
	}
	invs, err := p.Invocations(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(invs) != 2 || !slices.Equal(invs[0].Packages, []string{"m/b", "m/d", "m/a", "m/c"}) || !slices.Equal(invs[1].Packages, []string{"m/e"}) {
		t.Fatalf("invocations %+v, want the whole packages longest first (ties in plan order), then the cut package", invs)
	}
}

func TestInvocationsKeepThePlanOrderWithoutEstimates(t *testing.T) {
	p := ci.Plan{Shards: []ci.Shard{{Index: 0, Units: []string{"m/c", "m/a", "m/b"}}}}
	invs, err := p.Invocations(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(invs) != 1 || !slices.Equal(invs[0].Packages, []string{"m/c", "m/a", "m/b"}) {
		t.Fatalf("invocations %+v, want the plan order when nothing is estimated", invs)
	}
}
