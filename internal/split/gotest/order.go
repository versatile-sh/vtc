package gotest

import (
	"cmp"
	"slices"
	"time"
)

// LongestFirst returns pkgs ordered by recorded time, longest first, a package never measured at the median of the
// measured ones; ties keep their given order, so with nothing recorded the order is unchanged.
func LongestFirst(pkgs []string, t Times) []string {
	cost := make(map[string]time.Duration, len(pkgs))
	var known []time.Duration
	var unknown []string
	for _, p := range pkgs {
		if d, ok := recordedCost(p, t); ok {
			cost[p] = d
			known = append(known, d)
			continue
		}
		unknown = append(unknown, p)
	}
	mid := middle(known)
	for _, p := range unknown {
		cost[p] = mid
	}
	out := slices.Clone(pkgs)
	slices.SortStableFunc(out, func(a, b string) int { return cmp.Compare(cost[b], cost[a]) })
	return out
}
