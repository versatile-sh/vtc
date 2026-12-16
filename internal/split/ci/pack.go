package ci

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/split/partition"
)

const (
	swapItems  = 2000
	searchWork = 20_000_000
)

type bin struct {
	ids []string
	sum time.Duration
}

func pack(items []partition.Item, k int, exact bool) ([][]string, string, error) {
	lpt, err := partition.Split(items, k, partition.Budget{})
	if err != nil {
		return nil, "", err
	}
	weight := make(map[string]time.Duration, len(items))
	for _, it := range items {
		weight[it.ID] = it.Weight
	}
	bins := make([]bin, k)
	for i, b := range lpt.Bins {
		bins[i] = bin{ids: slices.Clone(b.IDs), sum: b.Weight}
	}
	method := "lpt+search"
	improve(bins, weight, len(items) <= swapItems)
	if exact && len(items) <= partition.Exact.MaxItems {
		res, err := partition.Split(items, k, partition.Exact)
		if err != nil {
			return nil, "", err
		}
		if res.Method != partition.MethodLPT && heaviestOf(res.Bins) < heaviest(bins) {
			for i, b := range res.Bins {
				bins[i] = bin{ids: slices.Clone(b.IDs), sum: b.Weight}
			}
			method = res.Method
		}
	}
	return arrange(bins), method, nil
}

func heaviest(bins []bin) time.Duration {
	var m time.Duration
	for _, b := range bins {
		m = max(m, b.sum)
	}
	return m
}

func heaviestOf(bins []partition.Bin) time.Duration {
	var m time.Duration
	for _, b := range bins {
		m = max(m, b.Weight)
	}
	return m
}

func improve(bins []bin, weight map[string]time.Duration, swaps bool) {
	work := 0
	for work < searchWork {
		h := 0
		for i, b := range bins {
			if b.sum > bins[h].sum {
				h = i
			}
		}
		if !move(bins, h, weight, &work) && (!swaps || !swap(bins, h, weight, &work)) {
			return
		}
	}
}

func move(bins []bin, h int, weight map[string]time.Duration, work *int) bool {
	*work += len(bins[h].ids) * len(bins)
	bestI, bestB, bestPeak := -1, -1, bins[h].sum
	for i, id := range bins[h].ids {
		w := weight[id]
		for b := range bins {
			if b == h {
				continue
			}
			if peak := max(bins[h].sum-w, bins[b].sum+w); peak < bestPeak {
				bestI, bestB, bestPeak = i, b, peak
			}
		}
	}
	if bestI < 0 {
		return false
	}
	id := bins[h].ids[bestI]
	bins[h].ids = slices.Delete(bins[h].ids, bestI, bestI+1)
	bins[h].sum -= weight[id]
	bins[bestB].ids = append(bins[bestB].ids, id)
	bins[bestB].sum += weight[id]
	return true
}

func swap(bins []bin, h int, weight map[string]time.Duration, work *int) bool {
	*work += len(bins[h].ids) * len(weight)
	bestI, bestB, bestJ, bestPeak := -1, -1, -1, bins[h].sum
	for i, a := range bins[h].ids {
		wa := weight[a]
		for b := range bins {
			if b == h {
				continue
			}
			for j, c := range bins[b].ids {
				wc := weight[c]
				if wc >= wa {
					continue
				}
				if peak := max(bins[h].sum-wa+wc, bins[b].sum-wc+wa); peak < bestPeak {
					bestI, bestB, bestJ, bestPeak = i, b, j, peak
				}
			}
		}
	}
	if bestI < 0 {
		return false
	}
	a, c := bins[h].ids[bestI], bins[bestB].ids[bestJ]
	bins[h].ids[bestI], bins[bestB].ids[bestJ] = c, a
	d := weight[a] - weight[c]
	bins[h].sum -= d
	bins[bestB].sum += d
	return true
}

func arrange(bins []bin) [][]string {
	for i := range bins {
		slices.Sort(bins[i].ids)
	}
	slices.SortStableFunc(bins, func(a, b bin) int {
		if a.sum != b.sum {
			return cmp.Compare(b.sum, a.sum)
		}
		return strings.Compare(first(a.ids), first(b.ids))
	})
	out := make([][]string, len(bins))
	for i, b := range bins {
		out[i] = append([]string{}, b.ids...)
	}
	return out
}

func consolidate(bins [][]string, weights map[string]time.Duration, overhead time.Duration) {
	for {
		costs := make([]time.Duration, len(bins))
		holders := map[string][]int{}
		cutBin := make([]bool, len(bins))
		var peak time.Duration
		for i, b := range bins {
			costs[i] = shardCost(b, weights, overhead)
			for _, pkg := range cutPackages(b) {
				holders[pkg] = append(holders[pkg], i)
				cutBin[i] = true
			}
			if cutBin[i] {
				peak = max(peak, costs[i])
			}
		}
		from, best := -1, consolidation{}
		for a, b := range bins {
			for _, pkg := range cutPackages(b) {
				if len(holders[pkg]) < 2 {
					continue
				}
				c := place(b, pkg, a, holders[pkg], costs, cutBin, weights, overhead)
				if c.peak <= peak && (from < 0 || c.peak < best.peak) {
					from, best = a, c
				}
			}
		}
		if from < 0 {
			return
		}
		var kept []string
		for _, u := range bins[from] {
			if to, ok := best.to[u]; ok {
				bins[to] = append(bins[to], u)
				continue
			}
			kept = append(kept, u)
		}
		bins[from] = kept
		for to := range best.targets {
			slices.Sort(bins[to])
		}
	}
}

type consolidation struct {
	to      map[string]int
	targets map[int]bool
	peak    time.Duration
}

func place(units []string, pkg string, from int, holders []int, costs []time.Duration, cutBin []bool, weights map[string]time.Duration, overhead time.Duration) consolidation {
	var moving []string
	var sum time.Duration
	for _, u := range units {
		if p, _, ok := strings.Cut(u, " "); ok && p == pkg {
			moving = append(moving, u)
			sum += weights[u]
		}
	}
	slices.SortStableFunc(moving, func(a, b string) int { return cmp.Compare(weights[b], weights[a]) })
	next := slices.Clone(costs)
	next[from] -= sum + overhead
	c := consolidation{to: map[string]int{}, targets: map[int]bool{}}
	for _, u := range moving {
		to := -1
		for _, h := range holders {
			if h != from && (to < 0 || next[h] < next[to]) {
				to = h
			}
		}
		next[to] += weights[u]
		c.to[u] = to
		c.targets[to] = true
	}
	for i, v := range next {
		if cutBin[i] {
			c.peak = max(c.peak, v)
		}
	}
	return c
}

func alone(bins [][]string, cut []string) []string {
	seen := map[string]int{}
	for _, b := range bins {
		for _, pkg := range cutPackages(b) {
			seen[pkg]++
		}
	}
	var out []string
	for _, pkg := range cut {
		if seen[pkg] == 1 {
			out = append(out, pkg)
		}
	}
	return out
}

func cutPackages(units []string) []string {
	var out []string
	for _, u := range units {
		if pkg, _, ok := strings.Cut(u, " "); ok && !slices.Contains(out, pkg) {
			out = append(out, pkg)
		}
	}
	slices.Sort(out)
	return out
}

func first(ids []string) string {
	if len(ids) == 0 {
		return "\xff"
	}
	return ids[0]
}
