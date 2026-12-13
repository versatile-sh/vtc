package ci

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/partition"
)

func TestExactSearchIsBoundedByNodesAndKeepsItsBestPacking(t *testing.T) {
	for k := 2; k <= 16; k++ {
		r := rand.New(rand.NewPCG(uint64(k), 7))
		items := make([]partition.Item, partition.Exact.MaxItems)
		var total time.Duration
		for i := range items {
			items[i] = partition.Item{ID: fmt.Sprint("u", i), Weight: time.Duration(r.IntN(5000)+1) * time.Millisecond}
			total += items[i].Weight
		}
		lpt, err := partition.Split(items, k, partition.Budget{})
		if err != nil {
			t.Fatal(err)
		}
		exact, err := partition.Split(items, k, partition.Exact)
		if err != nil {
			t.Fatal(err)
		}
		if exact.Nodes > partition.Exact.MaxNodes {
			t.Fatalf("k=%d: the exact search took %d steps, over its budget of %d", k, exact.Nodes, partition.Exact.MaxNodes)
		}
		bins, method, err := pack(items, k, true)
		if err != nil {
			t.Fatal(err)
		}
		again, method2, err := pack(items, k, true)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(bins, again) || method != method2 {
			t.Fatalf("k=%d: two packings of the same items differ (%s, %s)", k, method, method2)
		}
		weight := map[string]time.Duration{}
		for _, it := range items {
			weight[it.ID] = it.Weight
		}
		var peak, sum time.Duration
		seen := 0
		for _, b := range bins {
			var s time.Duration
			for _, id := range b {
				s += weight[id]
				seen++
			}
			peak, sum = max(peak, s), sum+s
		}
		if seen != len(items) || sum != total {
			t.Fatalf("k=%d: the packing holds %d of %d items", k, seen, len(items))
		}
		if peak > heaviestOf(lpt.Bins) {
			t.Fatalf("k=%d: the packing peak %s is above LPT's %s", k, peak, heaviestOf(lpt.Bins))
		}
	}
}
