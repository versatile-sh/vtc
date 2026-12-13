package partition_test

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/partition"
)

func item(id string, seconds int) partition.Item {
	return partition.Item{ID: id, Weight: time.Duration(seconds) * time.Second}
}

func mustSplit(t *testing.T, items []partition.Item, k int, budget partition.Budget) partition.Result {
	t.Helper()
	got, err := partition.Split(items, k, budget)
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	return got
}

func ckBudget(n int) partition.Budget {
	return partition.Budget{MaxItems: n, MaxNodes: 2_000_000}
}

func makespan(r partition.Result) time.Duration {
	var m time.Duration
	for _, b := range r.Bins {
		if b.Weight > m {
			m = b.Weight
		}
	}
	return m
}

func assertPartition(t *testing.T, items []partition.Item, k int, r partition.Result) {
	t.Helper()
	if len(r.Bins) != k {
		t.Fatalf("bins = %d, want %d", len(r.Bins), k)
	}
	weight := make(map[string]time.Duration, len(items))
	for _, it := range items {
		weight[it.ID] = it.Weight
	}
	seen := make(map[string]int, len(items))
	for i, b := range r.Bins {
		if !slices.IsSorted(b.IDs) {
			t.Fatalf("bin %d ids not sorted: %v", i, b.IDs)
		}
		var sum time.Duration
		for _, id := range b.IDs {
			w, ok := weight[id]
			if !ok {
				t.Fatalf("bin %d has unknown id %s", i, id)
			}
			seen[id]++
			sum += w
		}
		if sum != b.Weight {
			t.Fatalf("bin %d weight %s, sum of ids %s", i, b.Weight, sum)
		}
		if i > 0 {
			prev := r.Bins[i-1]
			if len(prev.IDs) == 0 && len(b.IDs) > 0 {
				t.Fatalf("empty bin before %v", b.IDs)
			}
			if len(prev.IDs) > 0 && len(b.IDs) > 0 && prev.Weight < b.Weight {
				t.Fatalf("bin weights out of order: %s then %s", prev.Weight, b.Weight)
			}
		}
	}
	if len(seen) != len(items) {
		t.Fatalf("covered %d ids, want %d", len(seen), len(items))
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("id %s appears %d times", id, n)
		}
	}
}

func TestSplitRefusesBadInput(t *testing.T) {
	items := []partition.Item{item("a", 1), item("b", 2)}
	cases := []struct {
		name   string
		items  []partition.Item
		k      int
		budget partition.Budget
	}{
		{name: "k of zero", items: items, k: 0},
		{name: "negative k", items: items, k: -3},
		{name: "duplicate ids", items: []partition.Item{item("a", 1), item("a", 4)}, k: 2},
		{name: "empty id", items: []partition.Item{{ID: "", Weight: time.Second}}, k: 1},
		{name: "negative weight", items: []partition.Item{{ID: "a", Weight: -time.Millisecond}}, k: 1},
		{name: "negative item cap", items: items, k: 2, budget: partition.Budget{MaxItems: -1}},
		{name: "negative node cap", items: items, k: 2, budget: partition.Budget{MaxNodes: -1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := partition.Split(tc.items, tc.k, tc.budget)
			if !errors.Is(err, partition.ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestSplitEdgeCases(t *testing.T) {
	ck := func(n int) partition.Budget { return ckBudget(max(n, 1)) }
	cases := []struct {
		name  string
		items []partition.Item
		k     int
		want  [][]string
	}{
		{name: "no items", k: 3, want: [][]string{nil, nil, nil}},
		{name: "one item", items: []partition.Item{item("a", 4)}, k: 1, want: [][]string{{"a"}}},
		{name: "k larger than the list", items: []partition.Item{item("b", 2), item("a", 5)}, k: 4, want: [][]string{{"a"}, {"b"}, nil, nil}},
		{name: "k equal to the list", items: []partition.Item{item("b", 1), item("a", 1)}, k: 2, want: [][]string{{"a"}, {"b"}}},
		{name: "zero weights", items: []partition.Item{item("c", 0), item("a", 0), item("b", 0)}, k: 2, want: [][]string{{"a", "b", "c"}, nil}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mustSplit(t, tc.items, tc.k, ck(len(tc.items)))
			assertPartition(t, tc.items, tc.k, got)
			if got.Method != partition.MethodCKK {
				t.Fatalf("method %s", got.Method)
			}
			ids := make([][]string, len(got.Bins))
			for i, b := range got.Bins {
				ids[i] = b.IDs
			}
			if !reflect.DeepEqual(ids, tc.want) {
				t.Fatalf("bins %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestCKKBeatsLongestProcessingTime(t *testing.T) {
	items := []partition.Item{
		item("a", 4), item("b", 4), item("c", 4),
		item("d", 3), item("e", 3), item("f", 3), item("g", 3),
	}
	exact := mustSplit(t, items, 3, ckBudget(len(items)))
	approx := mustSplit(t, items, 3, partition.Budget{})
	assertPartition(t, items, 3, exact)
	assertPartition(t, items, 3, approx)
	if exact.Method != partition.MethodCKK || approx.Method != partition.MethodLPT {
		t.Fatalf("methods %s %s", exact.Method, approx.Method)
	}
	if makespan(exact) != 9*time.Second {
		t.Fatalf("ckk makespan %s, want 9s", makespan(exact))
	}
	if makespan(approx) != 10*time.Second {
		t.Fatalf("lpt makespan %s, want 10s", makespan(approx))
	}
}

func TestSplitMatchesBruteForceOptimum(t *testing.T) {
	for n := 0; n <= 9; n++ {
		for k := 2; k <= 4; k++ {
			for seed := uint64(1); seed <= 4; seed++ {
				items := randomItems(seed, n)
				opt := bruteMakespan(weights(items), k)
				got := mustSplit(t, items, k, ckBudget(max(n, 1)))
				assertPartition(t, items, k, got)
				if got.Method != partition.MethodCKK {
					t.Fatalf("n=%d k=%d seed=%d method %s", n, k, seed, got.Method)
				}
				if makespan(got) != opt {
					t.Fatalf("n=%d k=%d seed=%d makespan %s, optimum %s", n, k, seed, makespan(got), opt)
				}
			}
		}
	}
}

func TestLPTStaysWithinGrahamBound(t *testing.T) {
	for n := 1; n <= 9; n++ {
		for k := 2; k <= 4; k++ {
			for seed := uint64(1); seed <= 4; seed++ {
				items := randomItems(seed+20, n)
				opt := bruteMakespan(weights(items), k)
				got := mustSplit(t, items, k, partition.Budget{})
				assertPartition(t, items, k, got)
				if got.Method != partition.MethodLPT {
					t.Fatalf("n=%d k=%d method %s", n, k, got.Method)
				}
				span := makespan(got)
				if span < opt {
					t.Fatalf("lpt %s beat optimum %s", span, opt)
				}
				if !graham(span, opt, k) {
					t.Fatalf("n=%d k=%d lpt %s above (4/3-1/(3k))*%s", n, k, span, opt)
				}
			}
		}
	}
}

func TestSplitIsDeterministicUnderShuffle(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	items := randomItems(3, 12)
	budgets := []partition.Budget{ckBudget(len(items)), {}}
	for _, budget := range budgets {
		want := mustSplit(t, items, 4, budget)
		for range 8 {
			shuffled := slices.Clone(items)
			rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
			got := mustSplit(t, shuffled, 4, budget)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("budget %+v changed the bins\n got %+v\nwant %+v", budget, got, want)
			}
		}
	}
	if !reflect.DeepEqual(items, randomItems(3, 12)) {
		t.Fatal("Split mutated its input")
	}
}

func TestBudgetFallbackReportsLPT(t *testing.T) {
	items := []partition.Item{
		item("a", 4), item("b", 4), item("c", 4),
		item("d", 3), item("e", 3), item("f", 3), item("g", 3),
	}
	cases := []struct {
		name   string
		budget partition.Budget
	}{
		{name: "too many items", budget: partition.Budget{MaxItems: 3}},
		{name: "node cap", budget: partition.Budget{MaxItems: len(items), MaxNodes: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mustSplit(t, items, 3, tc.budget)
			assertPartition(t, items, 3, got)
			if got.Method != partition.MethodLPT {
				t.Fatalf("method %s", got.Method)
			}
		})
	}
}

func TestLPTDoesWorkLinearInItsItemsAndShards(t *testing.T) {
	items := randomItems(8, 800)
	got := mustSplit(t, items, 8, partition.Budget{})
	assertPartition(t, items, 8, got)
	if got.Method != partition.MethodLPT || got.Nodes != 0 {
		t.Fatalf("method %s with %d units of search", got.Method, got.Nodes)
	}
	if again := mustSplit(t, items, 8, partition.Budget{}); !reflect.DeepEqual(again, got) {
		t.Fatal("two LPT splits of the same items differ")
	}
	allocs := testing.AllocsPerRun(5, func() {
		if _, err := partition.Split(items, 8, partition.Budget{}); err != nil {
			t.Fatal(err)
		}
	})
	if limit := float64(8 * 16); allocs > limit {
		t.Fatalf("LPT over 800 items and 8 shards made %.0f allocations, over %.0f", allocs, limit)
	}
}

func BenchmarkSplitLPT800(b *testing.B) {
	items := randomItems(8, 800)
	budget := partition.Budget{}
	b.ResetTimer()
	var got partition.Result
	for range b.N {
		var err error
		got, err = partition.Split(items, 8, budget)
		if err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if got.Method != partition.MethodLPT {
		b.Fatalf("method %s", got.Method)
	}
}

func BenchmarkSplitCKK40(b *testing.B) {
	items := ckkBenchItems()
	budget := partition.Budget{MaxItems: len(items), MaxNodes: 2_000_000}
	b.ResetTimer()
	var got partition.Result
	for range b.N {
		var err error
		got, err = partition.Split(items, 4, budget)
		if err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if got.Method != partition.MethodCKK || makespan(got) != 11*time.Second {
		b.Fatalf("method %s makespan %s", got.Method, makespan(got))
	}
}

func ckkBenchItems() []partition.Item {
	head := []int{5, 5, 5, 4, 4, 4, 4, 3, 3, 3}
	items := make([]partition.Item, 40)
	for i := range items {
		w := 0
		if i < len(head) {
			w = head[i]
		}
		items[i] = partition.Item{ID: fmt.Sprintf("j%02d", i), Weight: time.Duration(w) * time.Second}
	}
	return items
}

func randomItems(seed uint64, n int) []partition.Item {
	rng := rand.New(rand.NewPCG(seed, uint64(n)*17+3))
	items := make([]partition.Item, n)
	for i := range items {
		items[i] = partition.Item{
			ID:     fmt.Sprintf("t%02d-%d", i, seed),
			Weight: time.Duration(rng.IntN(21)) * time.Second,
		}
	}
	return items
}

func weights(items []partition.Item) []int64 {
	out := make([]int64, len(items))
	for i, it := range items {
		out[i] = int64(it.Weight)
	}
	return out
}

func bruteMakespan(w []int64, k int) time.Duration {
	if len(w) == 0 {
		return 0
	}
	order := slices.Clone(w)
	slices.Sort(order)
	slices.Reverse(order)
	best := int64(math.MaxInt64)
	bins := make([]int64, k)
	var rec func(int)
	rec = func(i int) {
		if i == len(order) {
			m := bins[0]
			for _, b := range bins[1:] {
				if b > m {
					m = b
				}
			}
			if m < best {
				best = m
			}
			return
		}
		for b := range k {
			bins[b] += order[i]
			if bins[b] < best {
				rec(i + 1)
			}
			bins[b] -= order[i]
		}
	}
	rec(0)
	return time.Duration(best)
}

func graham(lpt, opt time.Duration, k int) bool {
	left := uint64(3*k) * uint64(lpt)
	right := uint64(4*k-1) * uint64(opt)
	return left <= right
}

func TestExactSearchOfManyShardsNeverTakesMoreStepsThanItsBudget(t *testing.T) {
	for _, k := range []int{9, 16} {
		items := randomItems(uint64(k), 64)
		budget := partition.Budget{MaxItems: len(items), MaxNodes: partition.Exact.MaxNodes}
		got := mustSplit(t, items, k, budget)
		assertPartition(t, items, k, got)
		if got.Nodes > budget.MaxNodes {
			t.Fatalf("k=%d over 64 items took %d search steps, over the budget of %d (method %s): the step cap must bound every candidate merge", k, got.Nodes, budget.MaxNodes, got.Method)
		}
		if again := mustSplit(t, items, k, budget); !reflect.DeepEqual(again, got) {
			t.Fatalf("k=%d: two splits of the same items differ", k)
		}
	}
}

func TestNodeBudgetKeepsTheBestPackingFoundBeforeItRanOut(t *testing.T) {
	items := randomItems(5, 20)
	lpt := mustSplit(t, items, 4, partition.Budget{})
	full := mustSplit(t, items, 4, partition.Budget{MaxItems: len(items)})
	if full.Method != partition.MethodCKK || peak(full) >= peak(lpt) {
		t.Fatalf("the corpus must let the exact search beat LPT: ckk %s, lpt %s", peak(full), peak(lpt))
	}
	for nodes := 1; nodes <= 1<<20; nodes *= 2 {
		budget := partition.Budget{MaxItems: len(items), MaxNodes: nodes}
		got := mustSplit(t, items, 4, budget)
		assertPartition(t, items, 4, got)
		if got.Method != partition.MethodBest {
			continue
		}
		if peak(got) >= peak(lpt) {
			t.Fatalf("%d nodes: the kept packing %s is not lighter than LPT's %s", nodes, peak(got), peak(lpt))
		}
		rng := rand.New(rand.NewPCG(9, uint64(nodes)))
		for range 4 {
			shuffled := slices.Clone(items)
			rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
			if again := mustSplit(t, shuffled, 4, budget); !reflect.DeepEqual(again, got) {
				t.Fatalf("%d nodes: the kept packing changed under shuffle", nodes)
			}
		}
		return
	}
	t.Fatal("no node budget aborted after a packing lighter than LPT")
}

func peak(r partition.Result) time.Duration {
	var m time.Duration
	for _, b := range r.Bins {
		m = max(m, b.Weight)
	}
	return m
}

func heavyTailed(seed uint64, n int) []partition.Item {
	rng := rand.New(rand.NewPCG(seed, uint64(n)))
	items := make([]partition.Item, n)
	for i := range items {
		u := 1 - rng.Float64()
		ms := math.Min(20/math.Pow(u, 1/1.2), 600_000)
		items[i] = partition.Item{ID: fmt.Sprintf("h%05d", i), Weight: time.Duration(ms * float64(time.Millisecond))}
	}
	return items
}

func TestExactSearchStaysWithinItsBudgetForAnyShardCount(t *testing.T) {
	for _, n := range []int{55, 500} {
		items := heavyTailed(uint64(n), n)
		budget := partition.Budget{MaxItems: n, MaxNodes: partition.Exact.MaxNodes}
		for k := 2; k <= 32; k++ {
			got := mustSplit(t, items, k, budget)
			assertPartition(t, items, k, got)
			if got.Nodes > budget.MaxNodes {
				t.Fatalf("n=%d k=%d: %d units of work, over the budget of %d", n, k, got.Nodes, budget.MaxNodes)
			}
			lpt := mustSplit(t, items, k, partition.Budget{})
			if peak(got) > peak(lpt) {
				t.Fatalf("n=%d k=%d: %s peak %s above LPT's %s", n, k, got.Method, peak(got), peak(lpt))
			}
			if again := mustSplit(t, items, k, budget); !reflect.DeepEqual(again, got) {
				t.Fatalf("n=%d k=%d: two splits of the same items differ", n, k)
			}
		}
	}
}

func TestExactSearchOfAHundredThousandItemsStaysWithinItsBudget(t *testing.T) {
	items := heavyTailed(1, 100_000)
	budget := partition.Budget{MaxItems: len(items), MaxNodes: partition.Exact.MaxNodes}
	for _, k := range []int{2, 256} {
		got := mustSplit(t, items, k, budget)
		if len(got.Bins) != k || got.Nodes > budget.MaxNodes {
			t.Fatalf("k=%d: %d bins after %d units of work, budget %d", k, len(got.Bins), got.Nodes, budget.MaxNodes)
		}
	}
}
