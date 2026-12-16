package ci

import (
	"slices"
	"testing"
	"time"
)

func TestNoPackageJoinsTheLongestOneWhileAnotherMachineHasRoomThoughOverheadIsZero(t *testing.T) {
	ms := time.Millisecond
	weights := map[string]time.Duration{"slow": 600 * ms, "mid": 300 * ms, "fast1": 10 * ms, "fast2": 10 * ms}
	for _, places := range []float64{1, 1.5, 2, 8} {
		for _, units := range (machine{places: places}).pack([]string{"fast1", "fast2", "mid", "slow"}, weights, 3) {
			if slices.Contains(units, "slow") && len(units) > 1 {
				t.Errorf("%v places: the longest package shares its machine: %v", places, units)
			}
		}
	}
}
