package timing

import (
	"runtime"
	"testing"
)

func estimateMallocs(t *testing.T, units int) uint64 {
	t.Helper()
	f, names := manyUnits(units)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	var total int64
	for _, name := range names {
		d, ok := f.Estimate(name)
		if !ok {
			t.Fatal("unknown")
		}
		total += d.Milliseconds()
	}
	runtime.ReadMemStats(&after)
	if total == 0 {
		t.Fatal("zero")
	}
	return after.Mallocs - before.Mallocs
}

func TestEstimateOf10000UnitsAllocatesLinearlyWithinBudget(t *testing.T) {
	small, large := estimateMallocs(t, 1000), estimateMallocs(t, 10000)
	t.Logf("1000 units: %d mallocs; 10000 units: %d mallocs", small, large)
	if limit := uint64(10_500); large > limit {
		t.Fatalf("estimating 10,000 units made %d allocations, the budget is %d", large, limit)
	}
	if large > 11*small {
		t.Fatalf("10x the units cost %.1fx the allocations, want at most 11x", float64(large)/float64(small))
	}
}
