package gotest

import (
	"maps"
	"slices"
	"strings"
	"time"
)

const methodKept = "kept"

// Layout is the units of each bin of a count plan, "pkg" or "pkg Test" for a cut package, in bin order; nil without bins.
func (p Plan) Layout() [][]string {
	if p.Bins == 0 {
		return nil
	}
	out := make([][]string, p.Bins)
	for _, sh := range p.Shards {
		if sh.Tests == nil {
			out[sh.Bin] = append(out[sh.Bin], sh.Packages...)
			continue
		}
		for _, name := range sh.Tests {
			out[sh.Bin] = append(out[sh.Bin], sh.Packages[0]+" "+name)
		}
	}
	return out
}

func (m *model) margin(best []Bin) time.Duration {
	return max(m.o, maxCost(best)/10)
}

func (m *model) previous(prev [][]string) ([]Bin, bool) {
	if len(prev) == 0 || len(prev) > m.k {
		return nil, false
	}
	listed := make(map[string]bool, len(m.pkgs))
	for _, p := range m.pkgs {
		listed[p] = true
	}
	whole := map[string]int{}
	tests := map[string]map[string]int{}
	groups := make([][]piece, len(prev))
	for i, units := range prev {
		if len(units) == 0 {
			return nil, false
		}
		cut := map[string][]string{}
		for _, u := range units {
			pkg, name, isTest := strings.Cut(u, " ")
			if !listed[pkg] {
				return nil, false
			}
			if !isTest {
				whole[pkg]++
				groups[i] = append(groups[i], piece{pkg: pkg})
				continue
			}
			if !slices.Contains(m.tests[pkg], name) {
				return nil, false
			}
			if tests[pkg] == nil {
				tests[pkg] = map[string]int{}
			}
			tests[pkg][name]++
			cut[pkg] = append(cut[pkg], name)
		}
		for _, pkg := range slices.Sorted(maps.Keys(cut)) {
			names := slices.Sorted(slices.Values(cut[pkg]))
			if len(names) == len(m.tests[pkg]) {
				names = nil
			}
			groups[i] = append(groups[i], piece{pkg: pkg, tests: names})
		}
	}
	for _, p := range m.pkgs {
		switch {
		case whole[p] == 1 && tests[p] == nil:
		case whole[p] == 0 && len(tests[p]) == len(m.tests[p]) && len(tests[p]) > 0:
			for _, n := range tests[p] {
				if n != 1 {
					return nil, false
				}
			}
		default:
			return nil, false
		}
	}
	bins := make([]Bin, 0, m.k)
	for _, g := range groups {
		bins = append(bins, m.bins([][]piece{g})[0])
	}
	for len(bins) < m.k {
		bins = append(bins, Bin{})
	}
	return bins, true
}
