package timing

import (
	"slices"
	"time"
)

// Level-change rule of Predict: a sample is a jump when it is more than JumpFactor times above or below the level of the
// samples before it and at least JumpFloor away from it; Window is how many recent samples make the level.
const (
	JumpFactor = 3
	JumpFloor  = 50 * time.Millisecond
	Window     = 4
)

// DefaultKeepPlans is how many recent plan generations keep a unit's timing alive when Prune is given no count.
const DefaultKeepPlans = 5

// Predict returns what the next plan should expect of unit: the nearest-rank p75 of its last Window samples since its
// last confirmed jump; a jump not yet confirmed by a second sample on the same side is used alone, for one plan.
func (f File) Predict(unit string) (time.Duration, bool) {
	u, ok := f.Units[unit]
	if !ok || len(u.Samples) == 0 {
		return 0, false
	}
	var ms []int64
	for _, s := range u.Samples {
		if s.Pass {
			ms = append(ms, s.Milliseconds)
		}
	}
	if len(ms) == 0 {
		for _, s := range u.Samples {
			ms = append(ms, s.Milliseconds)
		}
	}
	return time.Duration(predict(ms)) * time.Millisecond, true
}

func predict(ms []int64) int64 {
	start := 0
	for i := 1; i+1 < len(ms); i++ {
		if i <= start {
			continue
		}
		base := level(ms[start:i])
		if side := jump(base, ms[i]); side != 0 && side == jump(base, ms[i+1]) {
			start = i
		}
	}
	last := len(ms) - 1
	if last > start && jump(level(ms[start:last]), ms[last]) != 0 {
		return ms[last]
	}
	return level(ms[start:])
}

func level(ms []int64) int64 {
	if len(ms) > Window {
		ms = ms[len(ms)-Window:]
	}
	sorted := slices.Sorted(slices.Values(ms))
	return nearest(sorted, 3, 4)
}

func jump(base, v int64) int {
	floor := JumpFloor.Milliseconds()
	switch {
	case v > base*JumpFactor && v-base >= floor:
		return 1
	case v*JumpFactor < base && base-v >= floor:
		return -1
	}
	return 0
}

// PackageOverhead returns the nearest-rank p75 of the recorded per-package compile, link and start cost of a shard.
// ok is false when no shard recorded one.
func (f File) PackageOverhead() (time.Duration, bool) {
	if len(f.Overhead) == 0 {
		return 0, false
	}
	ms := make([]int64, len(f.Overhead))
	for i, s := range f.Overhead {
		ms[i] = s.Milliseconds
	}
	slices.Sort(ms)
	return time.Duration(nearest(ms, 3, 4)) * time.Millisecond, true
}

// Prune deletes the units no plan listed in the last keep generations (Seen at or below Plans-keep) and returns their
// names, sorted. A keep below 1 means DefaultKeepPlans; a file with no plan generation is left whole.
func (f *File) Prune(keep int) []string {
	if keep < 1 {
		keep = DefaultKeepPlans
	}
	if f.Plans == 0 {
		return nil
	}
	var gone []string
	for name, u := range f.Units {
		if u.Seen <= f.Plans-keep {
			gone = append(gone, name)
			delete(f.Units, name)
		}
	}
	slices.Sort(gone)
	return gone
}
