package partition

import (
	"fmt"
	"math"
	"slices"
	"time"
)

type grp struct {
	sum  []int64
	bits []uint64
}

type search struct {
	k        int
	words    int
	items    []numbered
	total    int64
	maxItem  int64
	nodes    int
	maxNodes int
	timed    bool
	now      func() time.Time
	deadline time.Time
	best     int64
	bestSum  []int64
	bestBits []uint64
	found    bool
	aborted  bool
	clocked  bool
	overflow bool
}

func karmarkarKarp(items []Item, k int, budget Budget) (Result, bool, error) {
	base, err := longest(items, k)
	if err != nil {
		return Result{}, false, err
	}
	if len(items) <= 1 || k >= len(items) {
		return base, true, nil
	}
	ordered := orderItems(items)
	s := &search{
		k:        k,
		words:    (len(ordered) + 63) / 64,
		items:    ordered,
		maxNodes: budget.MaxNodes,
		best:     heaviest(base.Bins),
	}
	for _, it := range ordered {
		s.total += it.w
		if it.w > s.maxItem {
			s.maxItem = it.w
		}
	}
	if budget.MaxTime > 0 {
		s.timed = true
		s.now = budget.Now
		s.deadline = budget.Now().Add(budget.MaxTime)
	}
	if s.proven() {
		return base, true, nil
	}
	s.dfs(initialGroups(ordered, k, s.words))
	if s.overflow {
		return Result{}, false, fmt.Errorf("%w: weight overflow", ErrInvalidInput)
	}
	if s.aborted && (s.clocked || !s.found) {
		return base, false, nil
	}
	if s.aborted {
		return Result{Bins: s.bins(), Method: MethodBest}, true, nil
	}
	if !s.found {
		return base, true, nil
	}
	return Result{Bins: s.bins()}, true, nil
}

func initialGroups(items []numbered, k, words int) []grp {
	gs := make([]grp, len(items))
	for i, it := range items {
		sum := make([]int64, k)
		sum[0] = it.w
		bits := make([]uint64, k*words)
		bits[i/64] |= 1 << uint(i%64)
		gs[i] = grp{sum: sum, bits: bits}
	}
	slices.SortFunc(gs, cmpGrpDesc)
	return gs
}

func (s *search) dfs(gs []grp) {
	if s.aborted || s.overflow || s.proven() {
		return
	}
	if s.over() {
		return
	}
	lb := gs[0].sum[0]
	if c := ceilDiv(s.total, int64(s.k)); c > lb {
		lb = c
	}
	if lb >= s.best || s.heavy(gs) {
		return
	}
	if len(gs) == 1 {
		s.keep(gs[0])
		return
	}
	branches := s.branches(gs[0], gs[1])
	if s.aborted {
		return
	}
	rest := gs[2:]
	for _, m := range branches {
		if s.aborted || s.overflow || s.proven() {
			return
		}
		s.dfs(insertDesc(rest, m))
	}
}

func (s *search) proven() bool {
	lb := s.maxItem
	if c := ceilDiv(s.total, int64(s.k)); c > lb {
		lb = c
	}
	return s.best <= lb
}

func (s *search) heavy(gs []grp) bool {
	if s.best == math.MaxInt64 {
		return false
	}
	threshold := (s.best + 1) / 2
	n := 0
	for _, g := range gs {
		if g.sum[0] >= threshold {
			n++
		}
	}
	return n > s.k
}

func (s *search) keep(g grp) {
	if g.sum[0] >= s.best {
		return
	}
	s.best = g.sum[0]
	s.bestSum = slices.Clone(g.sum)
	s.bestBits = slices.Clone(g.bits)
	s.found = true
}

func (s *search) over() bool {
	if s.maxNodes > 0 && s.nodes > s.maxNodes {
		s.aborted = true
	}
	if !s.aborted && s.timed && s.nodes%64 == 0 && !s.now().Before(s.deadline) {
		s.aborted, s.clocked = true, true
	}
	return s.aborted
}

func (s *search) branches(a, b grp) []grp {
	idx := make([]int, s.k)
	used := make([]bool, s.k)
	out := make([]grp, 0, 8)
	var walk func(int)
	walk = func(n int) {
		s.nodes++
		if s.overflow || s.over() {
			return
		}
		if n == s.k {
			out = append(out, s.merge(a, b, idx))
			return
		}
		tried := make([]int64, 0, s.k)
		for i := range s.k {
			v := b.sum[i]
			if used[i] || slices.Contains(tried, v) || (n > 0 && a.sum[n] == a.sum[n-1] && v > b.sum[idx[n-1]]) ||
				(a.sum[n] <= math.MaxInt64-v && a.sum[n]+v >= s.best) {
				continue
			}
			tried = append(tried, v)
			used[i], idx[n] = true, i
			walk(n + 1)
			used[i] = false
		}
	}
	walk(0)
	if s.overflow {
		return nil
	}
	slices.SortFunc(out, cmpMerge)
	return slices.CompactFunc(out, sameSums)
}

func (s *search) merge(a, b grp, perm []int) grp {
	type part struct {
		sum  int64
		bits []uint64
	}
	parts := make([]part, s.k)
	for i := range s.k {
		bi := perm[i]
		if a.sum[i] > math.MaxInt64-b.sum[bi] {
			s.overflow = true
			return grp{}
		}
		sum := a.sum[i] + b.sum[bi]
		bits := make([]uint64, s.words)
		copy(bits, a.bits[i*s.words:(i+1)*s.words])
		for w := range s.words {
			bits[w] |= b.bits[bi*s.words+w]
		}
		parts[i] = part{sum: sum, bits: bits}
	}
	slices.SortFunc(parts, func(x, y part) int {
		if x.sum != y.sum {
			if x.sum > y.sum {
				return -1
			}
			return 1
		}
		return cmpBits(x.bits, y.bits)
	})
	g := grp{sum: make([]int64, s.k), bits: make([]uint64, s.k*s.words)}
	for i, p := range parts {
		g.sum[i] = p.sum
		copy(g.bits[i*s.words:(i+1)*s.words], p.bits)
	}
	return g
}

func (s *search) bins() []Bin {
	bins := make([]Bin, s.k)
	for b := range s.k {
		bins[b].Weight = time.Duration(s.bestSum[b])
		for i, it := range s.items {
			if s.bestBits[b*s.words+i/64]&(1<<uint(i%64)) != 0 {
				bins[b].IDs = append(bins[b].IDs, it.id)
			}
		}
	}
	return arrange(bins)
}

func insertDesc(gs []grp, g grp) []grp {
	out := make([]grp, len(gs)+1)
	i := 0
	for i < len(gs) && cmpGrpDesc(gs[i], g) < 0 {
		out[i] = gs[i]
		i++
	}
	out[i] = g
	copy(out[i+1:], gs[i:])
	return out
}

func cmpGrpDesc(a, b grp) int {
	if c := cmpSums(b.sum, a.sum); c != 0 {
		return c
	}
	return cmpBits(a.bits, b.bits)
}

func cmpMerge(a, b grp) int {
	if c := cmpSums(a.sum, b.sum); c != 0 {
		return c
	}
	return cmpBits(a.bits, b.bits)
}

func cmpSums(a, b []int64) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func cmpBits(a, b []uint64) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return len(a) - len(b)
}

func sameSums(a, b grp) bool {
	return cmpSums(a.sum, b.sum) == 0
}

func ceilDiv(total, k int64) int64 {
	if total <= 0 || k <= 0 {
		return 0
	}
	return (total + k - 1) / k
}
