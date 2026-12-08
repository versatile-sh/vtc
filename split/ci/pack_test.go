package ci

import "testing"

func TestExactSearchWorkIsBoundedByNodesNotByTheClock(t *testing.T) {
	for k := 2; k <= 16; k++ {
		for n := 1; n <= exactItems; n++ {
			nodes := exactNodes(k, n)
			if nodes == 0 {
				continue
			}
			cost := k * ((n + 63) / 64)
			for i := 2; i <= k; i++ {
				cost *= i
			}
			if nodes > exactNodeCap || nodes < exactFloor || nodes*cost > exactWork {
				t.Fatalf("k=%d n=%d: %d nodes of cost %d exceed the work budget %d", k, n, nodes, cost, exactWork)
			}
		}
	}
}
