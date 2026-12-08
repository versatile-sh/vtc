package ci

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/split/partition"
)

const (
	swapItems  = 2000
	searchWork = 20_000_000
	exactWork  = 500_000
	exactFloor = 1000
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
	if nodes := exactNodes(k, len(items)); exact && len(items) <= exactItems && nodes > 0 {
		res, err := partition.Split(items, k, partition.Budget{MaxItems: exactItems, MaxNodes: nodes})
		if err != nil {
			return nil, "", err
		}
		if res.Method == partition.MethodCKK && heaviestOf(res.Bins) < heaviest(bins) {
			for i, b := range res.Bins {
				bins[i] = bin{ids: slices.Clone(b.IDs), sum: b.Weight}
			}
			method = partition.MethodCKK
		}
	}
	return arrange(bins), method, nil
}

func exactNodes(k, n int) int {
	cost := k * ((n + 63) / 64)
	for i := 2; i <= k && cost <= exactWork; i++ {
		cost *= i
	}
	nodes := min(exactWork/max(cost, 1), exactNodeCap)
	if nodes < exactFloor {
		return 0
	}
	return nodes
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

func first(ids []string) string {
	if len(ids) == 0 {
		return "\xff"
	}
	return ids[0]
}
