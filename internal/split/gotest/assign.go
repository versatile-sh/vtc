package gotest

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/split/partition"
)

// DefaultOverhead is the cost of one go test package invocation (load, link, start) assumed until a shard records one.
const DefaultOverhead = 300 * time.Millisecond

// AssignInput is what Assign packs: the listed packages, the listed tests of each package it may cut, the recorded
// times, the shard count, the cost of one package invocation (DefaultOverhead when zero), the previous Plan.Layout and Merges.
type AssignInput struct {
	Packages []string
	Tests    map[string][]string
	Times    Times
	Count    int
	Overhead time.Duration
	Previous [][]string
	Merges   bool
}

// Call is one go test invocation of a bin: whole packages, or Tests of the one cut package it names, and its cost.
type Call struct {
	Packages []string
	Tests    []string
	Cost     time.Duration
}

// Bin is one shard of an Assignment: its calls, its units ("pkg", or "pkg Test" for a cut package) and its cost.
type Bin struct {
	Calls []Call
	Units []string
	Cost  time.Duration
}

// Assignment is the bins, slowest first, the packages cut by test, the method, the slowest bin, the ideal (all bin costs
// over Count) and the packages heavier than the ideal that stay whole, with why.
type Assignment struct {
	Bins    []Bin
	Cut     []string
	Method  string
	Max     time.Duration
	Ideal   time.Duration
	Unsplit []Unsplit
}

// Assign packs the packages into exactly Count bins, minimizing the slowest bin and cutting a package by test when that pays;
// it keeps a still valid Previous layout unless the best packing beats it by more than one overhead or a tenth of the slowest bin.
func Assign(in AssignInput) (Assignment, error) {
	if in.Count < 1 {
		return Assignment{}, fmt.Errorf("%w: the shard count must be at least 1", ErrInvalidInput)
	}
	if in.Overhead < 0 {
		return Assignment{}, fmt.Errorf("%w: the overhead must not be negative", ErrInvalidInput)
	}
	m := newModel(in)
	if len(m.pkgs) == 0 {
		return Assignment{Method: partition.MethodLPT}, nil
	}
	cuts := map[string]int{}
	cur, _, err := m.pack(cuts, false)
	if err != nil {
		return Assignment{}, err
	}
	tried := map[string]bool{}
	for {
		p := m.next(cur, cuts, tried)
		if p == "" {
			break
		}
		tried[p] = true
		best, bestMax := 0, maxCost(cur)
		var bestBins []Bin
		for b := 2; b <= min(m.k, len(m.tests[p])); b++ {
			cuts[p] = b
			bins, _, err := m.pack(cuts, false)
			if err != nil {
				return Assignment{}, err
			}
			if mx := maxCost(bins); mx < bestMax {
				best, bestMax, bestBins = b, mx, bins
			}
		}
		if best == 0 {
			delete(cuts, p)
			break
		}
		cuts[p], cur = best, bestBins
	}
	if cur, err = m.spread(cur, cuts); err != nil {
		return Assignment{}, err
	}
	prev, kept := m.previous(in.Previous)
	method := partition.MethodLPT
	if in.Merges && len(cuts) == 0 && !(kept && hasCut(prev)) {
		return m.result(cur, method), nil
	}
	if exact, how, err := m.pack(cuts, true); err != nil {
		return Assignment{}, err
	} else if maxCost(exact) <= maxCost(cur) {
		cur, method = exact, how
	}
	if kept && maxCost(prev) <= maxCost(cur)+m.margin(cur) {
		cur, method = prev, methodKept
	}
	return m.result(cur, method), nil
}

func (m *model) spread(cur []Bin, cuts map[string]int) ([]Bin, error) {
	order := slices.Clone(m.pkgs)
	slices.SortStableFunc(order, func(a, b string) int { return cmpDesc(m.cost[a], m.cost[b]) })
	for filled(cur) < m.k {
		stepped := false
		for _, p := range order {
			if m.tests[p] == nil || cuts[p] >= len(m.tests[p]) {
				continue
			}
			old := cuts[p]
			for b := max(old, 1) + 1; b <= len(m.tests[p]) && !stepped; b++ {
				cuts[p] = b
				bins, _, err := m.pack(cuts, false)
				if err != nil {
					return nil, err
				}
				if maxCost(bins) <= maxCost(cur) && filled(bins) > filled(cur) {
					cur, stepped = bins, true
				}
			}
			if stepped {
				break
			}
			if old == 0 {
				delete(cuts, p)
			} else {
				cuts[p] = old
			}
		}
		if !stepped {
			break
		}
	}
	return cur, nil
}

func hasCut(bins []Bin) bool {
	return slices.ContainsFunc(bins, func(b Bin) bool {
		return slices.ContainsFunc(b.Calls, func(c Call) bool { return c.Tests != nil })
	})
}

func filled(bins []Bin) int {
	n := 0
	for _, b := range bins {
		if len(b.Calls) > 0 {
			n++
		}
	}
	return n
}

func cmpDesc(a, b time.Duration) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}

type model struct {
	k     int
	o     time.Duration
	pkgs  []string
	cost  map[string]time.Duration
	tsum  map[string]time.Duration
	tests map[string][]string
	tcost map[string]map[string]time.Duration
	why   map[string]string
}

func newModel(in AssignInput) *model {
	m := &model{k: in.Count, o: in.Overhead, cost: map[string]time.Duration{}, tsum: map[string]time.Duration{},
		tests: map[string][]string{}, tcost: map[string]map[string]time.Duration{}, why: map[string]string{}}
	if m.o == 0 {
		m.o = DefaultOverhead
	}
	m.pkgs = slices.Compact(slices.Sorted(slices.Values(in.Packages)))
	var known []time.Duration
	var unknown []string
	for _, p := range m.pkgs {
		if d, ok := recordedCost(p, in.Times); ok {
			m.cost[p] = d
			known = append(known, d)
			continue
		}
		unknown = append(unknown, p)
	}
	for _, p := range unknown {
		m.cost[p] = middle(known)
	}
	for _, p := range m.pkgs {
		m.cuttable(p, in)
	}
	return m
}

func recordedCost(p string, t Times) (time.Duration, bool) {
	if d, ok := t.Packages[p]; ok {
		return d, true
	}
	if len(t.Tests[p]) == 0 {
		return 0, false
	}
	var sum time.Duration
	for _, d := range t.Tests[p] {
		sum += d
	}
	return sum, true
}

func (m *model) cuttable(p string, in AssignInput) {
	listed, ok := in.Tests[p]
	if !ok {
		m.why[p] = "not cut by test"
		return
	}
	tests := slices.Compact(slices.Sorted(slices.Values(listed)))
	recorded := in.Times.Tests[p]
	var known []time.Duration
	var sum time.Duration
	for _, name := range tests {
		if d, ok := recorded[name]; ok {
			known = append(known, d)
			sum += d
		}
	}
	switch {
	case len(tests) < 2:
		m.why[p] = "fewer than two tests listed"
		return
	case len(known) < 2:
		m.why[p] = "fewer than two of its tests have a recorded time"
		return
	case len(RunPattern(tests)) > PatternBudget:
		m.why[p] = fmt.Sprintf("its test names need a -run pattern over the %d-byte budget", PatternBudget)
		return
	}
	est := middle(known)
	m.tcost[p] = map[string]time.Duration{}
	for _, name := range tests {
		d, ok := recorded[name]
		if !ok {
			d = est
			sum += d
		}
		m.tcost[p][name] = d
	}
	m.tests[p], m.tsum[p] = tests, sum
}

func middle(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(ds))
	return s[(len(s)-1)/2]
}

func (m *model) next(cur []Bin, cuts map[string]int, tried map[string]bool) string {
	var total time.Duration
	for _, b := range cur {
		total += b.Cost
	}
	ideal := total / time.Duration(m.k)
	best := ""
	for _, p := range m.pkgs {
		if cuts[p] > 0 || tried[p] || m.tests[p] == nil || m.o+m.cost[p] <= ideal {
			continue
		}
		if best == "" || m.cost[p] > m.cost[best] {
			best = p
		}
	}
	return best
}

type piece struct {
	pkg   string
	tests []string
}

func (m *model) pieces(cuts map[string]int) ([]piece, error) {
	var out []piece
	for _, p := range m.pkgs {
		b := cuts[p]
		if b < 2 {
			out = append(out, piece{pkg: p})
			continue
		}
		items := make([]partition.Item, len(m.tests[p]))
		for i, name := range m.tests[p] {
			items[i] = partition.Item{ID: name, Weight: m.tcost[p][name]}
		}
		res, err := partition.Split(items, b, partition.Budget{})
		if err != nil {
			return nil, fmt.Errorf("bucket the tests of %s: %w", p, err)
		}
		for _, bin := range res.Bins {
			if len(bin.IDs) > 0 {
				out = append(out, piece{pkg: p, tests: bin.IDs})
			}
		}
	}
	return out, nil
}

func (m *model) weight(pc piece) time.Duration {
	if pc.tests == nil {
		return m.o + m.cost[pc.pkg]
	}
	var sum, longest time.Duration
	for _, name := range pc.tests {
		d := m.tcost[pc.pkg][name]
		sum += d
		longest = max(longest, d)
	}
	whole, all := m.cost[pc.pkg], m.tsum[pc.pkg]
	if whole >= all {
		return m.o + whole - all + sum
	}
	return m.o + max(time.Duration(float64(sum)*float64(whole)/float64(all)), longest)
}

func (m *model) pack(cuts map[string]int, exact bool) ([]Bin, string, error) {
	pcs, err := m.pieces(cuts)
	if err != nil {
		return nil, "", err
	}
	items := make([]partition.Item, len(pcs))
	byID := make(map[string]piece, len(pcs))
	for i, pc := range pcs {
		id := strconv.Itoa(i)
		items[i] = partition.Item{ID: id, Weight: m.weight(pc)}
		byID[id] = pc
	}
	budget := partition.Budget{}
	if exact {
		budget = partition.Exact
	}
	res, err := partition.Split(items, m.k, budget)
	if err != nil {
		return nil, "", fmt.Errorf("assign %d invocations to %d shards: %w", len(items), m.k, err)
	}
	groups := make([][]piece, len(res.Bins))
	for i, b := range res.Bins {
		for _, id := range b.IDs {
			groups[i] = append(groups[i], byID[id])
		}
	}
	return m.bins(fillEmpty(m.merged(groups), m.weight)), res.Method, nil
}

func (m *model) merged(groups [][]piece) [][]piece {
	out := make([][]piece, len(groups))
	for i, g := range groups {
		at := map[string]int{}
		for _, pc := range g {
			j, seen := at[pc.pkg]
			if !seen || pc.tests == nil {
				at[pc.pkg] = len(out[i])
				out[i] = append(out[i], piece{pkg: pc.pkg, tests: slices.Clone(pc.tests)})
				continue
			}
			out[i][j].tests = append(out[i][j].tests, pc.tests...)
		}
		for j := range out[i] {
			slices.Sort(out[i][j].tests)
			if out[i][j].tests != nil && len(out[i][j].tests) == len(m.tests[out[i][j].pkg]) {
				out[i][j].tests = nil
			}
		}
	}
	return out
}

func fillEmpty(groups [][]piece, weight func(piece) time.Duration) [][]piece {
	for {
		empty := slices.IndexFunc(groups, func(g []piece) bool { return len(g) == 0 })
		if empty < 0 {
			return groups
		}
		from, at := -1, -1
		for i, g := range groups {
			if len(g) < 2 {
				continue
			}
			for j, pc := range g {
				if from < 0 || lighter(pc, groups[from][at], weight) {
					from, at = i, j
				}
			}
		}
		if from < 0 {
			return groups
		}
		groups[empty] = []piece{groups[from][at]}
		groups[from] = slices.Delete(groups[from], at, at+1)
	}
}

func lighter(a, b piece, weight func(piece) time.Duration) bool {
	if wa, wb := weight(a), weight(b); wa != wb {
		return wa < wb
	}
	return pieceKey(a) < pieceKey(b)
}

func pieceKey(pc piece) string {
	if pc.tests == nil {
		return pc.pkg
	}
	return pc.pkg + " " + pc.tests[0]
}

func (m *model) bins(groups [][]piece) []Bin {
	out := make([]Bin, 0, len(groups))
	for _, g := range groups {
		var b Bin
		var whole Call
		var parts []Call
		for _, pc := range g {
			w := m.weight(pc)
			b.Cost += w
			if pc.tests == nil {
				whole.Packages = append(whole.Packages, pc.pkg)
				whole.Cost += w
				b.Units = append(b.Units, pc.pkg)
				continue
			}
			parts = append(parts, Call{Packages: []string{pc.pkg}, Tests: pc.tests, Cost: w})
			for _, name := range pc.tests {
				b.Units = append(b.Units, pc.pkg+" "+name)
			}
		}
		if len(whole.Packages) > 0 {
			slices.Sort(whole.Packages)
			b.Calls = append(b.Calls, whole)
		}
		slices.SortFunc(parts, func(x, y Call) int { return strings.Compare(x.Packages[0], y.Packages[0]) })
		b.Calls = append(b.Calls, parts...)
		slices.Sort(b.Units)
		out = append(out, b)
	}
	slices.SortStableFunc(out, func(x, y Bin) int {
		if x.Cost != y.Cost {
			if x.Cost > y.Cost {
				return -1
			}
			return 1
		}
		return slices.Compare(x.Units, y.Units)
	})
	return out
}

func maxCost(bins []Bin) time.Duration {
	var mx time.Duration
	for _, b := range bins {
		mx = max(mx, b.Cost)
	}
	return mx
}

func (m *model) result(bins []Bin, method string) Assignment {
	a := Assignment{Bins: bins, Method: method, Max: maxCost(bins)}
	var total time.Duration
	for _, b := range bins {
		total += b.Cost
	}
	a.Ideal = total / time.Duration(m.k)
	cut := map[string]bool{}
	for _, b := range bins {
		for _, c := range b.Calls {
			if c.Tests != nil {
				cut[c.Packages[0]] = true
			}
		}
	}
	a.Cut = slices.Sorted(maps.Keys(cut))
	for _, p := range m.pkgs {
		if cut[p] || m.o+m.cost[p] <= a.Ideal {
			continue
		}
		why := m.why[p]
		if why == "" {
			why = "cutting it by test does not shorten the slowest shard"
		}
		a.Unsplit = append(a.Unsplit, Unsplit{Package: p, Reason: fmt.Sprintf("over the even share %s, whole (est %s): %s",
			a.Ideal.Round(time.Millisecond), (m.o + m.cost[p]).Round(time.Millisecond), why)})
	}
	return a
}
