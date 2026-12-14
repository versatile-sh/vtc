package ci

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/partition"
)

const subsetMark = "\x00"

// Lane is the go test commands one worker of a shard runs in order, while the other lanes run theirs at once.
type Lane struct {
	Invocations []Invocation
}

// Units names what the lane runs: a whole package by its import path, a subset of a package as "path Test" each.
func (l Lane) Units() []string {
	var out []string
	for _, inv := range l.Invocations {
		if inv.Run == "" {
			out = append(out, inv.Packages...)
			continue
		}
		for _, t := range inv.Tests {
			out = append(out, inv.Packages[0]+" "+t)
		}
	}
	return out
}

type laneGroup struct {
	pkg    string
	est    time.Duration
	tests  []string
	testMS map[string]time.Duration
	fixed  bool
	solo   bool
}

func (g laneGroup) score(overhead time.Duration) time.Duration {
	return g.est + overhead
}

func (g laneGroup) cuttable() bool {
	return !g.solo && len(g.tests) >= 2 && len(gotest.RunPattern(g.tests)) <= gotest.PatternBudget
}

// Lanes splits shard i across at most workers lanes; procs is GOMAXPROCS. One worker, or a shard with nothing to
// split, is the single lane of Invocations.
func (p Plan) Lanes(shard, workers, procs int) ([]Lane, error) {
	invs, err := p.Invocations(shard)
	if err != nil {
		return nil, err
	}
	if workers < 1 {
		return nil, fmt.Errorf("%w: workers must be at least 1", ErrInvalid)
	}
	if workers == 1 || p.Even {
		return p.finishLanes(shard, []Lane{{Invocations: invs}})
	}
	if p.hasSubtestUnits(shard) {
		return p.finishLanes(shard, pace(invs, workers, procs))
	}
	groups := p.shardGroups(shard)
	if len(groups) == 0 {
		return p.finishLanes(shard, pace(invs, workers, procs))
	}
	overhead := time.Duration(p.OverheadMS) * time.Millisecond
	kept, err := chooseCuts(groups, workers, overhead)
	if err != nil {
		return nil, err
	}
	if len(kept) == 0 && len(invs) == 1 {
		return p.finishLanes(shard, pace(invs, workers, procs))
	}
	bins, err := packGroups(groups, kept, workers, overhead)
	if err != nil {
		return nil, err
	}
	var filled [][]string
	for _, ids := range bins {
		if len(ids) > 0 {
			filled = append(filled, ids)
		}
	}
	if len(filled) <= 1 {
		return p.finishLanes(shard, pace(invs, workers, procs))
	}
	by := map[string]laneGroup{}
	for _, g := range groups {
		by[g.pkg] = g
	}
	var lanes []Lane
	for _, ids := range filled {
		lanes = append(lanes, laneFrom(ids, by, p.Listing.Tests))
	}
	return p.finishLanes(shard, lanes)
}

func (p Plan) finishLanes(shard int, lanes []Lane) ([]Lane, error) {
	if err := p.checkLaneCoverage(shard, lanes); err != nil {
		return nil, err
	}
	return lanes, nil
}

func pace(invs []Invocation, workers, procs int) []Lane {
	if workers != procs && workers != 1 {
		for i := range invs {
			if invs[i].Run == "" || len(invs) == 1 {
				invs[i].P = workers
				break
			}
		}
	}
	return []Lane{{Invocations: invs}}
}

func (p Plan) shardGroups(shard int) []laneGroup {
	var wholes []string
	tests := map[string][]string{}
	for _, u := range p.Shards[shard].Units {
		pkg, test, isTest := strings.Cut(u, " ")
		if !isTest {
			wholes = append(wholes, pkg)
			continue
		}
		tests[pkg] = append(tests[pkg], test)
	}
	var groups []laneGroup
	for _, pkg := range wholes {
		groups = append(groups, p.wholeGroup(pkg))
	}
	for _, pkg := range slices.Sorted(maps.Keys(tests)) {
		groups = append(groups, p.subsetGroup(pkg, tests[pkg]))
	}
	return groups
}

func (p Plan) wholeGroup(pkg string) laneGroup {
	g := laneGroup{pkg: pkg, est: time.Duration(p.EstimatesMS[pkg]) * time.Millisecond}
	if slices.Contains(p.TestMain, pkg) || len(p.TestEstimatesMS[pkg]) == 0 || len(p.Listing.Tests[pkg]) == 0 {
		return g
	}
	g.testMS = make(map[string]time.Duration, len(p.Listing.Tests[pkg]))
	for _, test := range p.Listing.Tests[pkg] {
		g.tests = append(g.tests, test)
		g.testMS[test] = time.Duration(p.TestEstimatesMS[pkg][test]) * time.Millisecond
	}
	return g
}

func (p Plan) subsetGroup(pkg string, tests []string) laneGroup {
	g := laneGroup{pkg: pkg, fixed: true, solo: slices.Contains(p.TestMain, pkg), testMS: map[string]time.Duration{}}
	g.tests = listedOrder(p.Listing.Tests[pkg], tests)
	for _, test := range g.tests {
		d := time.Duration(p.EstimatesMS[pkg+" "+test]) * time.Millisecond
		g.testMS[test] = d
		g.est += d
	}
	return g
}

func chooseCuts(groups []laneGroup, workers int, overhead time.Duration) (map[string]bool, error) {
	var total time.Duration
	for _, g := range groups {
		total += g.score(overhead)
	}
	target := total / time.Duration(workers)
	var cands []laneGroup
	for _, g := range groups {
		if g.score(overhead) > target && g.cuttable() {
			cands = append(cands, g)
		}
	}
	slices.SortFunc(cands, func(a, b laneGroup) int {
		if a.score(overhead) != b.score(overhead) {
			return cmp.Compare(b.score(overhead), a.score(overhead))
		}
		return strings.Compare(a.pkg, b.pkg)
	})
	kept := map[string]bool{}
	if len(cands) == 0 {
		return kept, nil
	}
	current, _, err := layoutGroups(groups, kept, workers, overhead)
	if err != nil {
		return nil, err
	}
	for _, g := range cands {
		trial := maps.Clone(kept)
		trial[g.pkg] = true
		cost, _, err := layoutGroups(groups, trial, workers, overhead)
		if err != nil {
			return nil, err
		}
		if current-cost > overhead {
			kept = trial
			current = cost
		}
	}
	return kept, nil
}

func packGroups(groups []laneGroup, cut map[string]bool, workers int, overhead time.Duration) ([][]string, error) {
	_, bins, err := layoutGroups(groups, cut, workers, overhead)
	return bins, err
}

func layoutGroups(groups []laneGroup, cut map[string]bool, workers int, overhead time.Duration) (time.Duration, [][]string, error) {
	by := make(map[string]laneGroup, len(groups))
	var items []partition.Item
	for _, g := range groups {
		by[g.pkg] = g
		if cut[g.pkg] {
			n := len(g.tests)
			for _, test := range g.tests {
				items = append(items, partition.Item{
					ID:     g.pkg + " " + test,
					Weight: testWeight(g.testMS[test], overhead, n, workers),
				})
			}
			continue
		}
		id := g.pkg
		if g.fixed {
			id = subsetMark + g.pkg
		}
		items = append(items, partition.Item{ID: id, Weight: g.score(overhead)})
	}
	bins, _, err := pack(items, workers, false)
	if err != nil {
		return 0, nil, fmt.Errorf("lane partition: %w", err)
	}
	var makespan time.Duration
	for _, ids := range bins {
		if len(ids) == 0 {
			continue
		}
		makespan = max(makespan, laneRealCost(ids, by, overhead))
	}
	return makespan, bins, nil
}

func testWeight(est, overhead time.Duration, n, workers int) time.Duration {
	share := overhead * time.Duration(min(n, workers)) / time.Duration(n)
	return max(est+share, time.Millisecond)
}

func laneRealCost(ids []string, by map[string]laneGroup, overhead time.Duration) time.Duration {
	weights := map[string]time.Duration{}
	var units []string
	for _, id := range ids {
		switch {
		case strings.HasPrefix(id, subsetMark):
			g := by[id[len(subsetMark):]]
			for _, test := range g.tests {
				u := g.pkg + " " + test
				units = append(units, u)
				weights[u] = g.testMS[test]
			}
		default:
			pkg, test, isTest := strings.Cut(id, " ")
			if !isTest {
				units = append(units, id)
				weights[id] = by[id].est
				continue
			}
			units = append(units, id)
			weights[id] = by[pkg].testMS[test]
		}
	}
	return shardCost(units, weights, overhead)
}

func laneFrom(ids []string, by map[string]laneGroup, listing map[string][]string) Lane {
	var wholes []string
	tests := map[string][]string{}
	for _, id := range ids {
		if strings.HasPrefix(id, subsetMark) {
			pkg := id[len(subsetMark):]
			tests[pkg] = append(tests[pkg], by[pkg].tests...)
			continue
		}
		pkg, test, isTest := strings.Cut(id, " ")
		if !isTest {
			wholes = append(wholes, id)
			continue
		}
		tests[pkg] = append(tests[pkg], test)
	}
	var invs []Invocation
	if len(wholes) > 0 {
		slices.Sort(wholes)
		invs = append(invs, Invocation{Packages: wholes, P: 1})
	}
	for _, pkg := range slices.Sorted(maps.Keys(tests)) {
		names := listedOrder(listing[pkg], tests[pkg])
		invs = append(invs, Invocation{Packages: []string{pkg}, Run: gotest.RunPattern(names), Tests: names})
	}
	return Lane{Invocations: invs}
}

func listedOrder(listing, tests []string) []string {
	out := slices.Clone(tests)
	rank := make(map[string]int, len(listing))
	for i, name := range listing {
		rank[name] = i + 1
	}
	slices.SortFunc(out, func(a, b string) int {
		ra, rb := rank[a], rank[b]
		if ra == 0 {
			ra = len(listing) + 1
		}
		if rb == 0 {
			rb = len(listing) + 1
		}
		if ra != rb {
			return cmp.Compare(ra, rb)
		}
		return strings.Compare(a, b)
	})
	return out
}

func (p Plan) checkLaneCoverage(shard int, lanes []Lane) error {
	got := map[string]int{}
	for _, lane := range lanes {
		for _, u := range lane.Units() {
			got[u]++
		}
	}
	used := map[string]bool{}
	for _, u := range p.Shards[shard].Units {
		pkg, _, isTest := strings.Cut(u, " ")
		if isTest {
			if got[u] != 1 {
				return fmt.Errorf("%w: unit %q is in %d lanes", ErrInvalid, u, got[u])
			}
			used[u] = true
			continue
		}
		if got[pkg] > 0 {
			if got[pkg] != 1 {
				return fmt.Errorf("%w: unit %q is in %d lanes", ErrInvalid, pkg, got[pkg])
			}
			for k := range got {
				if k != pkg && strings.HasPrefix(k, pkg+" ") {
					return fmt.Errorf("%w: package %s is both whole and cut", ErrInvalid, pkg)
				}
			}
			used[pkg] = true
			continue
		}
		tests := p.Listing.Tests[pkg]
		if len(tests) == 0 {
			return fmt.Errorf("%w: package %s is missing from the lanes", ErrInvalid, pkg)
		}
		for _, test := range tests {
			id := pkg + " " + test
			if got[id] != 1 {
				return fmt.Errorf("%w: package %s is cut without %s", ErrInvalid, pkg, test)
			}
			used[id] = true
		}
	}
	for u, n := range got {
		if !used[u] || n != 1 {
			return fmt.Errorf("%w: lane unit %q is outside shard %d", ErrInvalid, u, shard)
		}
	}
	return nil
}
