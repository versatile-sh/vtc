package playwright

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// MethodLanes packs pieces so each shard's worker lanes, scheduled as Playwright schedules them, finish together.
const MethodLanes = "lanes"

type job struct {
	key  string
	rank int
	file string
	cost time.Duration
}

type laneShard struct {
	jobs   []job
	pieces []int
	sum    time.Duration
}

func fileOrder(a, b string) int {
	pa, pb := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if c := cmp.Or(strings.Compare(strings.ToLower(pa[i]), strings.ToLower(pb[i])), strings.Compare(pa[i], pb[i])); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(pa), len(pb))
}

func jobOrder(a, b job) int {
	return cmp.Or(cmp.Compare(a.rank, b.rank), fileOrder(a.file, b.file), strings.Compare(a.key, b.key))
}

func (s laneShard) with(j job, file time.Duration) []job {
	out := slices.Clone(s.jobs)
	if i := slices.IndexFunc(out, func(o job) bool { return o.key == j.key }); i >= 0 {
		out[i].cost += j.cost
		return out
	}
	j.cost += file
	i, _ := slices.BinarySearchFunc(out, j, jobOrder)
	return slices.Insert(out, i, j)
}

func (s laneShard) holds(key string) bool {
	return slices.ContainsFunc(s.jobs, func(o job) bool { return o.key == key })
}

func schedule(jobs []job, workers int) []time.Duration {
	lanes := make([]time.Duration, workers)
	for _, j := range jobs {
		lanes[slices.Index(lanes, slices.Min(lanes))] += j.cost
	}
	return lanes
}

func packLanes(pieces []piece, jobs []job, count, workers int, file time.Duration) ([]laneShard, [][]time.Duration) {
	shards := make([]laneShard, count)
	order := make([]int, len(pieces))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Or(cmp.Compare(pieces[b].cost, pieces[a].cost), strings.Compare(pieces[a].key, pieces[b].key))
	})
	for _, n := range order {
		j := jobs[n]
		best, bestSpan := -1, time.Duration(0)
		for i, s := range shards {
			span := slices.Max(schedule(s.with(j, file), workers))
			if best < 0 || span < bestSpan || span == bestSpan && (s.holds(j.key) && !shards[best].holds(j.key) || s.holds(j.key) == shards[best].holds(j.key) && s.sum < shards[best].sum) {
				best, bestSpan = i, span
			}
		}
		s := &shards[best]
		s.jobs = s.with(j, file)
		s.pieces = append(s.pieces, n)
		s.sum += j.cost
	}
	lanes := make([][]time.Duration, count)
	for i, s := range shards {
		lanes[i] = schedule(s.jobs, workers)
	}
	return shards, lanes
}

func jobsOf(pieces []piece, projects map[string]int, fullyParallel bool) []job {
	out := make([]job, len(pieces))
	for i, pc := range pieces {
		key := pc.project + "\x00" + pc.file
		if fullyParallel || pc.apart {
			key += "\x00" + pc.key
		}
		out[i] = job{key: key, rank: projects[pc.project], file: pc.file, cost: pc.cost}
	}
	return out
}
