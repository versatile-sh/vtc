package partition

import (
	"cmp"
	"slices"
	"time"
)

type part struct {
	sum int64
	ref int
}

type group struct {
	off int
	n   int
}

type link struct {
	left, right int
}

type search struct {
	k        int
	items    []numbered
	lb       int64
	maxItem  int64
	work     int
	maxWork  int
	merges   int
	best     int64
	bestIDs  [][]int
	found    bool
	aborted  bool
	parts    []part
	links    []link
	choice   []int
	used     []bool
	walkMark int
}

func karmarkarKarp(items []Item, k int, budget Budget) (Result, bool, error) {
	base, err := longest(items, k)
	if err != nil {
		return Result{}, false, err
	}
	if len(items) <= 1 || k >= len(items) {
		return base, true, nil
	}
	s := newSearch(orderItems(items), k, budget.MaxNodes, heaviest(base.Bins))
	if s.proven() {
		return base, true, nil
	}
	s.dfs(s.initialGroups())
	switch {
	case s.aborted && !s.found:
		base.Nodes = s.work
		return base, false, nil
	case s.aborted:
		return Result{Bins: s.bins(), Method: MethodBest, Nodes: s.work}, true, nil
	case !s.found:
		base.Nodes = s.work
		return base, true, nil
	}
	return Result{Bins: s.bins(), Nodes: s.work}, true, nil
}

func newSearch(ordered []numbered, k, maxWork int, best int64) *search {
	s := &search{k: k, items: ordered, maxWork: maxWork, best: best}
	var total int64
	for _, it := range ordered {
		total += it.w
		s.maxItem = max(s.maxItem, it.w)
	}
	s.lb = max(s.maxItem, ceilDiv(total, int64(k)))
	s.parts = make([]part, len(ordered), 2*len(ordered))
	for i, it := range ordered {
		s.parts[i] = part{sum: it.w, ref: i}
	}
	return s
}

func (s *search) initialGroups() []group {
	gs := make([]group, len(s.items))
	for i := range gs {
		gs[i] = group{off: i, n: 1}
	}
	return gs
}

func (s *search) charge(units int) bool {
	if s.aborted {
		return false
	}
	if s.maxWork > 0 && s.work+units > s.maxWork {
		s.aborted = true
		return false
	}
	s.work += units
	return true
}

func (s *search) proven() bool {
	return s.best <= s.lb
}

func (s *search) top(g group) int64 {
	return s.parts[g.off].sum
}

func (s *search) dead(gs []group) bool {
	if s.aborted || s.proven() {
		return true
	}
	if s.top(gs[0]) >= s.best {
		return true
	}
	return len(gs) > s.k && s.top(gs[s.k]) >= (s.best+1)/2
}

func (s *search) dfs(gs []group) {
	if s.dead(gs) {
		return
	}
	if len(gs) == 1 {
		s.keep(gs[0])
		return
	}
	a, b := gs[0], gs[1]
	mark := s.walkMark
	s.walkMark += a.n
	for len(s.choice) < s.walkMark {
		s.choice = append(s.choice, 0)
	}
	used := len(s.used)
	for range b.n {
		s.used = append(s.used, false)
	}
	s.walk(gs, mark, used, 0, b.n, 0)
	s.used = s.used[:used]
	s.walkMark = mark
}

func (s *search) walk(gs []group, mark, used, pos, unused int, prev int64) {
	a, b := gs[0], gs[1]
	if pos == a.n {
		s.child(gs, mark, used, unused)
		return
	}
	av := s.parts[a.off+pos].sum
	tied := pos > 0 && av == s.parts[a.off+pos-1].sum
	if !s.charge(1) {
		return
	}
	if unused < s.k-pos {
		s.choice[mark+pos] = -1
		s.walk(gs, mark, used, pos+1, unused, 0)
	}
	last := int64(-1)
	for j := b.n - 1; j >= 0; j-- {
		if s.dead(gs) || !s.charge(1) {
			return
		}
		if s.used[used+j] {
			continue
		}
		v := s.parts[b.off+j].sum
		if v == last {
			continue
		}
		if (tied && v > prev) || av+v >= s.best {
			return
		}
		last = v
		s.used[used+j] = true
		s.choice[mark+pos] = j
		s.walk(gs, mark, used, pos+1, unused-1, v)
		s.used[used+j] = false
	}
}

func (s *search) child(gs []group, mark, used, unused int) {
	a, b := gs[0], gs[1]
	size := a.n + unused
	if !s.charge(size) {
		return
	}
	s.merges++
	off, linkMark := len(s.parts), len(s.links)
	for pos := range a.n {
		p := s.parts[a.off+pos]
		if j := s.choice[mark+pos]; j >= 0 {
			q := s.parts[b.off+j]
			p = part{sum: p.sum + q.sum, ref: s.join(p.ref, q.ref)}
		}
		s.parts = append(s.parts, p)
	}
	for j := range b.n {
		if !s.used[used+j] {
			s.parts = append(s.parts, s.parts[b.off+j])
		}
	}
	slices.SortFunc(s.parts[off:], cmpPartDesc)
	m := group{off: off, n: size}
	rest := gs[2:]
	p := s.slot(rest, m)
	if s.charge(p) {
		copy(gs[1:1+p], rest[:p])
		gs[1+p] = m
		s.dfs(gs[1:])
		copy(gs[2:2+p], gs[1:1+p])
		gs[0], gs[1] = a, b
	}
	s.parts = s.parts[:off]
	s.links = s.links[:linkMark]
}

func (s *search) slot(gs []group, g group) int {
	lo, hi := 0, len(gs)
	for lo < hi {
		mid := (lo + hi) / 2
		if s.cmpDesc(gs[mid], g) > 0 {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo
}

func (s *search) join(x, y int) int {
	s.links = append(s.links, link{left: x, right: y})
	return len(s.items) + len(s.links) - 1
}

func (s *search) cmpDesc(x, y group) int {
	n := max(x.n, y.n)
	for i := range n {
		var xv, yv int64
		if i < x.n {
			xv = s.parts[x.off+i].sum
		}
		if i < y.n {
			yv = s.parts[y.off+i].sum
		}
		if xv != yv {
			if xv > yv {
				return -1
			}
			return 1
		}
	}
	return 0
}

func (s *search) keep(g group) {
	if s.top(g) >= s.best || !s.charge(len(s.items)) {
		return
	}
	s.best = s.top(g)
	s.bestIDs = s.bestIDs[:0]
	for i := range g.n {
		s.bestIDs = append(s.bestIDs, s.collect(s.parts[g.off+i].ref, nil))
	}
	s.found = true
}

func (s *search) collect(ref int, out []int) []int {
	stack := []int{ref}
	for len(stack) > 0 {
		r := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if r < len(s.items) {
			out = append(out, r)
			continue
		}
		l := s.links[r-len(s.items)]
		stack = append(stack, l.right, l.left)
	}
	return out
}

func (s *search) bins() []Bin {
	bins := make([]Bin, s.k)
	for b, ids := range s.bestIDs {
		for _, i := range ids {
			bins[b].IDs = append(bins[b].IDs, s.items[i].id)
			bins[b].Weight += time.Duration(s.items[i].w)
		}
	}
	return arrange(bins)
}

func cmpPartDesc(x, y part) int {
	if x.sum != y.sum {
		if x.sum > y.sum {
			return -1
		}
		return 1
	}
	return cmp.Compare(x.ref, y.ref)
}

func ceilDiv(total, k int64) int64 {
	if total <= 0 || k <= 0 {
		return 0
	}
	return (total + k - 1) / k
}
