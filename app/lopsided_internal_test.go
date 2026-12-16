package app

import (
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func shardsOf(ms ...int64) []ci.Shard {
	out := make([]ci.Shard, len(ms))
	for i, v := range ms {
		out[i] = ci.Shard{Index: i, EstimateMS: v}
	}
	return out
}

func TestThePlanWarnsWhenOneShardIsMoreThanTwiceTheMedian(t *testing.T) {
	w := lopsidedShardWarning(shardsOf(100000, 1800000, 120000, 90000))
	if !strings.Contains(w, "shard 1") || !strings.Contains(w, "warning") {
		t.Fatalf("warning %q, want one naming shard 1", w)
	}
}

func TestThePlanStaysQuietForBalancedOrTinyPlans(t *testing.T) {
	for _, s := range [][]ci.Shard{shardsOf(100, 110, 120, 90), shardsOf(100, 5000), shardsOf(100, 200, 250), shardsOf()} {
		if w := lopsidedShardWarning(s); w != "" {
			t.Fatalf("warning %q for %v, want none", w, s)
		}
	}
}
