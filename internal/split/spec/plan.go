package spec

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/split/partition"
	"github.com/versatile-sh/vtc/internal/timing"
)

const (
	defaultRate = 8 * time.Microsecond
	defaultCost = time.Second
)

// Input is the specs to pack into Count shards, or shards of Target each: Unit says what they are, Times and Ended are the time and end of
// the last runs by path, Start is what a shard takes to start, PerSpec what a spec costs beside its time, Default the time of an unknown one.
type Input struct {
	Unit    string
	Specs   []File
	Times   map[string]time.Duration
	Ended   map[string]string
	Count   int
	Target  time.Duration
	Start   time.Duration
	PerSpec time.Duration
	Default time.Duration
}

// PlannedSpec is one spec of a plan with its estimate; Known is false when the estimate is a guess, from its size when it has one.
// Last is timing.Failed or timing.Flaky for a spec that its last recorded run left so, which goes first in its shard.
type PlannedSpec struct {
	Path       string `json:"path"`
	Size       int64  `json:"size,omitempty"`
	EstimateMS int64  `json:"estimate_ms"`
	Known      bool   `json:"known"`
	Last       string `json:"last,omitempty"`
}

// Recorded is the summed estimate of those of the specs that have a recorded time, nil when none has.
func (p Plan) Recorded(specs []string) *int64 {
	var total int64
	known := false
	for _, s := range p.Specs {
		if s.Known && slices.Contains(specs, s.Path) {
			total, known = total+s.EstimateMS, true
		}
	}
	if !known {
		return nil
	}
	return &total
}

// PlannedShard is the specs one shard runs, in the order it runs them, and its estimated time; Index starts at 0.
type PlannedShard struct {
	Index      int      `json:"index"`
	Specs      []string `json:"specs"`
	EstimateMS int64    `json:"estimate_ms"`
}

// Layout is the shards of one split; Balanced is false when no recorded time guided it.
type Layout struct {
	Specs    []PlannedSpec
	Shards   []PlannedShard
	Method   string
	Balanced bool
	Notes    []string
}

// Build packs every spec into exactly one shard so the heaviest shard is as light as possible; the same input gives the same shards.
// Ended changes the order inside a shard, never its specs. A spec weighs at least a millisecond, and a shard may be left with none.
func Build(in Input) (Layout, error) {
	if len(in.Specs) == 0 {
		return Layout{}, fmt.Errorf("%w to plan (fix: check files or list)", ErrNoSpecs)
	}
	specs, costs, blank := estimate(in)
	out := Layout{Specs: specs}
	var total time.Duration
	items := make([]partition.Item, len(out.Specs))
	guessed := 0
	for i, s := range out.Specs {
		cost := max(costs[i]+in.PerSpec, time.Millisecond)
		items[i] = partition.Item{ID: s.Path, Weight: cost}
		total += cost
		if !s.Known {
			guessed++
		}
	}
	count := in.Count
	if count < 1 {
		count = countFor(total, in.Target-in.Start, len(items))
	}
	packed, err := partition.Split(items, count, partition.Exact)
	if err != nil {
		return Layout{}, fmt.Errorf("%w: %w (fix: list each spec once)", ErrInvalidInput, err)
	}
	out.Method, out.Balanced = packed.Method, guessed < len(items)
	early := 0
	for i := range out.Specs {
		if ended := in.Ended[out.Specs[i].Path]; ended == timing.Failed || ended == timing.Flaky {
			out.Specs[i].Last = ended
			early++
		}
	}
	for i, bin := range packed.Bins {
		shard := PlannedShard{Index: i, Specs: failedFirst(bin.IDs, in.Ended)}
		if len(bin.IDs) > 0 {
			shard.EstimateMS = (bin.Weight + in.Start).Milliseconds()
		} else {
			shard.Specs = []string{}
		}
		out.Shards = append(out.Shards, shard)
	}
	switch {
	case !out.Balanced && in.Unit == UnitName:
		out.Notes = append(out.Notes, "no recorded time: every name weighs the same, so the estimates are guesses until a run records times")
	case !out.Balanced:
		out.Notes = append(out.Notes, "no recorded time: balanced by file size, so the estimates are guesses until a run records times")
	case guessed > 0 && in.Unit == UnitName:
		out.Notes = append(out.Notes, fmt.Sprintf("%d of %d names have no recorded time and are estimated at %s each", guessed, len(items), blank.Round(time.Millisecond)))
	case guessed > 0:
		out.Notes = append(out.Notes, fmt.Sprintf("%d of %d specs have no recorded time and are estimated from their size", guessed, len(items)))
	}
	if early > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d of %d specs failed or were flaky in their last recorded run and go first in their shard", early, len(items)))
	}
	if share := total / time.Duration(min(count, len(items))); count > 1 {
		for i, it := range items {
			if out.Specs[i].Known && it.Weight > share {
				out.Notes = append(out.Notes, fmt.Sprintf("%s takes %s, over an even share of %s; a spec is never cut, so the run takes at least that long",
					it.ID, it.Weight.Round(time.Millisecond), share.Round(time.Millisecond)))
			}
		}
	}
	return out, nil
}

func failedFirst(specs []string, ended map[string]string) []string {
	rank := map[string]int{timing.Failed: -2, timing.Flaky: -1}
	return slices.SortedStableFunc(slices.Values(specs), func(a, b string) int { return rank[ended[a]] - rank[ended[b]] })
}

func countFor(total, room time.Duration, most int) int {
	if room <= 0 {
		return most
	}
	return min(most, max(1, int((total+room-1)/room)))
}

func estimate(in Input) (specs []PlannedSpec, costs []time.Duration, blank time.Duration) {
	files := slices.Clone(in.Specs)
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	specs, costs = make([]PlannedSpec, len(files)), make([]time.Duration, len(files))
	var rates []float64
	var known []time.Duration
	for i, f := range files {
		specs[i] = PlannedSpec{Path: f.Path, Size: f.Size}
		d, ok := in.Times[f.Path]
		if !ok {
			continue
		}
		specs[i].Known, costs[i] = true, d
		known = append(known, d)
		if f.Size > 0 {
			rates = append(rates, float64(d)/float64(f.Size))
		}
	}
	rate := float64(defaultRate)
	if len(rates) > 0 {
		slices.Sort(rates)
		rate = rates[len(rates)/2]
	}
	blank = cmp.Or(in.Default, defaultCost)
	if in.Default == 0 && len(known) > 0 {
		slices.Sort(known)
		blank = known[len(known)/2]
	}
	for i := range specs {
		switch {
		case specs[i].Known:
		case specs[i].Size > 0:
			costs[i] = time.Duration(rate * float64(specs[i].Size))
		default:
			costs[i] = blank
		}
		specs[i].EstimateMS = costs[i].Round(time.Millisecond).Milliseconds()
	}
	return specs, costs, blank
}
