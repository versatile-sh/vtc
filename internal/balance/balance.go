// Package balance packs units of work with estimated costs into shards that finish together.
package balance

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrInvalidInput reports options or units that cannot be balanced.
var ErrInvalidInput = errors.New("invalid input")

// ErrIncomplete reports shards that miss a unit, repeat one or hold one that was never given.
var ErrIncomplete = errors.New("incomplete split")

// Unit is one indivisible piece of work; Cost is used only when Known is true.
type Unit struct {
	ID    string
	Cost  time.Duration
	Known bool
}

// Options sets exactly one of Target, the wanted cost per shard, or Count, a fixed shard count.
type Options struct {
	Target time.Duration
	Count  int
}

// Shard is one group of unit ids with its estimated cost; Oversized marks a lone unit above the target.
type Shard struct {
	IDs       []string
	Cost      time.Duration
	Oversized bool
}

// Quality describes how even the shards are; Ratio is Min divided by Max, so 1 is perfect balance.
type Quality struct {
	Max   time.Duration
	Min   time.Duration
	Ratio float64
}

// Result holds the ordered shards, the oversized unit ids, the cost given to unknown units and the quality.
type Result struct {
	Shards    []Shard
	Oversized []string
	Estimate  time.Duration
	Quality   Quality
}

// Split places units into shards by longest-processing-time-first; the output does not depend on input order.
// With a target, oversized units get their own shard and the rest get ceil(rest cost / target) shards.
func Split(units []Unit, opts Options) (Result, error) {
	if err := validate(units, opts); err != nil {
		return Result{}, err
	}
	if len(units) == 0 {
		return Result{Quality: Measure(nil)}, nil
	}
	estimate := median(units)
	var known, unknown, oversized []Unit
	for _, u := range units {
		switch {
		case !u.Known:
			unknown = append(unknown, u)
		case opts.Target > 0 && u.Cost > opts.Target:
			oversized = append(oversized, u)
		default:
			known = append(known, u)
		}
	}
	n := opts.Count
	if opts.Target > 0 {
		n = binCount(known, len(unknown), estimate, opts.Target)
	}
	bins := make([]Shard, n)
	slices.SortFunc(unknown, func(a, b Unit) int { return strings.Compare(a.ID, b.ID) })
	for i, u := range unknown {
		b := &bins[i%n]
		b.IDs = append(b.IDs, u.ID)
		b.Cost += estimate
	}
	slices.SortFunc(known, byCostThenID)
	for _, u := range known {
		b := &bins[lightest(bins)]
		b.IDs = append(b.IDs, u.ID)
		b.Cost += u.Cost
	}
	result := Result{Estimate: estimate}
	for _, b := range bins {
		if len(b.IDs) > 0 {
			result.Shards = append(result.Shards, b)
		}
	}
	slices.SortFunc(oversized, byCostThenID)
	for _, u := range oversized {
		result.Shards = append(result.Shards, Shard{IDs: []string{u.ID}, Cost: u.Cost, Oversized: true})
		result.Oversized = append(result.Oversized, u.ID)
	}
	for i := range result.Shards {
		slices.Sort(result.Shards[i].IDs)
	}
	slices.SortFunc(result.Shards, func(a, b Shard) int {
		if a.Cost != b.Cost {
			if a.Cost > b.Cost {
				return -1
			}
			return 1
		}
		return strings.Compare(a.IDs[0], b.IDs[0])
	})
	result.Quality = Measure(costs(result.Shards))
	return result, nil
}

// Verify returns an error wrapping ErrIncomplete that names every unit in no shard, in several, or never given.
func Verify(units []Unit, shards []Shard) error {
	seen := make(map[string]int, len(units))
	given := make(map[string]bool, len(units))
	for _, u := range units {
		given[u.ID] = true
	}
	for _, s := range shards {
		for _, id := range s.IDs {
			seen[id]++
		}
	}
	var missing, doubled, unexpected []string
	for id := range given {
		if seen[id] == 0 {
			missing = append(missing, id)
		}
	}
	for id, n := range seen {
		if !given[id] {
			unexpected = append(unexpected, id)
		} else if n > 1 {
			doubled = append(doubled, id)
		}
	}
	return Problem(missing, doubled, unexpected)
}

// Problem builds the ErrIncomplete error for the named ids, or returns nil when every list is empty.
func Problem(missing, doubled, unexpected []string) error {
	var parts []string
	for _, p := range []struct {
		label string
		ids   []string
	}{{"missing", missing}, {"doubled", doubled}, {"unexpected", unexpected}} {
		if len(p.ids) == 0 {
			continue
		}
		ids := slices.Clone(p.ids)
		slices.Sort(ids)
		parts = append(parts, fmt.Sprintf("%s %s", p.label, strings.Join(ids, ", ")))
	}
	if len(parts) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrIncomplete, strings.Join(parts, "; "))
}

// Measure reports the max and min of the given shard costs and their ratio; no costs give a ratio of 1.
func Measure(costs []time.Duration) Quality {
	if len(costs) == 0 {
		return Quality{Ratio: 1}
	}
	q := Quality{Max: slices.Max(costs), Min: slices.Min(costs)}
	if q.Max == 0 {
		q.Ratio = 1
	} else {
		q.Ratio = float64(q.Min) / float64(q.Max)
	}
	return q
}

func validate(units []Unit, opts Options) error {
	switch {
	case opts.Target < 0 || opts.Count < 0:
		return fmt.Errorf("%w: target and count must not be negative", ErrInvalidInput)
	case (opts.Target > 0) == (opts.Count > 0):
		return fmt.Errorf("%w: set exactly one of target and count", ErrInvalidInput)
	}
	ids := make(map[string]bool, len(units))
	for _, u := range units {
		switch {
		case u.ID == "":
			return fmt.Errorf("%w: unit with an empty id", ErrInvalidInput)
		case ids[u.ID]:
			return fmt.Errorf("%w: duplicate unit %q", ErrInvalidInput, u.ID)
		case u.Known && u.Cost < 0:
			return fmt.Errorf("%w: unit %q has a negative cost", ErrInvalidInput, u.ID)
		}
		ids[u.ID] = true
	}
	return nil
}

func median(units []Unit) time.Duration {
	var known []time.Duration
	for _, u := range units {
		if u.Known {
			known = append(known, u.Cost)
		}
	}
	if len(known) == 0 {
		return 0
	}
	slices.Sort(known)
	mid := len(known) / 2
	if len(known)%2 == 1 {
		return known[mid]
	}
	return known[mid-1] + (known[mid]-known[mid-1])/2
}

func binCount(known []Unit, unknown int, estimate, target time.Duration) int {
	total := time.Duration(unknown) * estimate
	for _, u := range known {
		total += u.Cost
	}
	n := int((total + target - 1) / target)
	return max(n, 1)
}

func lightest(bins []Shard) int {
	best := 0
	for i := 1; i < len(bins); i++ {
		if bins[i].Cost < bins[best].Cost {
			best = i
		}
	}
	return best
}

func byCostThenID(a, b Unit) int {
	if a.Cost != b.Cost {
		if a.Cost > b.Cost {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}

func costs(shards []Shard) []time.Duration {
	out := make([]time.Duration, len(shards))
	for i, s := range shards {
		out[i] = s.Cost
	}
	return out
}
