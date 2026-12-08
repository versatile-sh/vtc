package partition

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

var suiteMS = []int{1147, 1034, 1009, 947, 943, 922, 912, 911, 888, 869, 833, 829, 828, 827, 773, 255, 241, 204, 171, 162, 118, 114, 95, 92, 84, 80, 74, 71, 70, 64, 62, 61, 61, 56, 46, 46, 45, 44, 44, 42, 40, 37, 35, 35, 35, 35, 34, 32, 31, 31, 30, 30, 29, 24, 17}

func suiteItems() []Item {
	items := make([]Item, len(suiteMS))
	for i, ms := range suiteMS {
		items[i] = Item{ID: fmt.Sprintf("f%02d", i), Weight: time.Duration(ms) * time.Millisecond}
	}
	return items
}

func tailed(seed uint64, n int) []Item {
	rng := rand.New(rand.NewPCG(seed, 5))
	items := make([]Item, n)
	for i := range items {
		ms := math.Min(20/math.Pow(1-rng.Float64(), 1/1.2), 600_000)
		items[i] = Item{ID: fmt.Sprintf("t%04d", i), Weight: time.Duration(ms * float64(time.Millisecond))}
	}
	return items
}

func searchOf(t *testing.T, items []Item, k, maxWork int) *search {
	t.Helper()
	base, err := longest(items, k)
	if err != nil {
		t.Fatal(err)
	}
	s := newSearch(orderItems(items), k, maxWork, heaviest(base.Bins))
	if !s.proven() {
		s.dfs(s.initialGroups())
	}
	return s
}

func TestEveryMergeIsChargedAndItsMemoryReleased(t *testing.T) {
	corpora := map[string][]Item{"suite55": suiteItems(), "tailed55": tailed(1, 55), "tailed500": tailed(2, 500)}
	for name, items := range corpora {
		for _, k := range []int{2, 3, 4, 5, 6, 7, 8, 16, 32} {
			s := searchOf(t, items, k, Exact.MaxNodes)
			if s.work > Exact.MaxNodes || s.merges > s.work {
				t.Fatalf("%s k=%d: %d merges in %d units of work, budget %d", name, k, s.merges, s.work, Exact.MaxNodes)
			}
			if !s.proven() && s.merges == 0 {
				t.Fatalf("%s k=%d: the search stopped before its first merge", name, k)
			}
			if len(s.parts) != len(items) || len(s.links) != 0 || len(s.used) != 0 || s.walkMark != 0 {
				t.Fatalf("%s k=%d: %d parts, %d links, %d marks left after the search", name, k, len(s.parts), len(s.links), len(s.used))
			}
		}
	}
}

func BenchmarkSplitSuiteByShardCount(b *testing.B) {
	items := suiteItems()
	for k := 2; k <= 8; k++ {
		b.Run(fmt.Sprint("k=", k), func(b *testing.B) {
			var merges, work int
			for range b.N {
				base, _ := longest(items, k)
				s := newSearch(orderItems(items), k, 8_000_000, heaviest(base.Bins))
				s.dfs(s.initialGroups())
				merges, work = s.merges, s.work
			}
			b.ReportMetric(float64(merges), "merges/op")
			b.ReportMetric(float64(work), "units/op")
		})
	}
}
