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
	WildFactor = 100
)

// DefaultKeepPlans is how many recent plan generations keep a unit's timing alive when Prune is given no count.
const DefaultKeepPlans = 5

// Predict returns the p75 of unit's last Window+1 samples, raised at once to a jump up or a level confirmed since the
// last jump; it falls only as that p75 falls. A unit that jumped twice lately gets that p75 alone, and a newest sample
// WildFactor times below every earlier one in the window is trusted alone.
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
	tail := ms[max(len(ms)-Window-1, 0):]
	if wildlyBelow(tail) {
		return tail[len(tail)-1]
	}
	floor := nearest(slices.Sorted(slices.Values(tail)), 3, 4)
	if jumps(tail) >= 2 {
		return floor
	}
	return max(floor, byLevel(ms))
}

func wildlyBelow(tail []int64) bool {
	if len(tail) < 2 {
		return false
	}
	last := tail[len(tail)-1]
	for _, v := range tail[:len(tail)-1] {
		if last*WildFactor >= v || v-last < JumpFloor.Milliseconds() {
			return false
		}
	}
	return true
}

func byLevel(ms []int64) int64 {
	start := 0
	spikes := map[int]bool{}
	for i := 1; i+1 < len(ms); i++ {
		if i <= start {
			continue
		}
		base := levelOf(ms, start, i, spikes)
		side, next := jump(base, ms[i]), jump(base, ms[i+1])
		switch {
		case side != 0 && side == next:
			start = i
			clear(spikes)
		case side > 0 && next == 0:
			spikes[i] = true
		}
	}
	last := len(ms) - 1
	if last > start {
		base := levelOf(ms, start, last, spikes)
		if jump(base, ms[last]) != 0 {
			return max(base, ms[last])
		}
	}
	return levelOf(ms, start, len(ms), spikes)
}

func levelOf(ms []int64, from, to int, spikes map[int]bool) int64 {
	if len(spikes) != 1 {
		return level(ms[from:to])
	}
	kept := make([]int64, 0, to-from)
	for i := from; i < to; i++ {
		if !spikes[i] {
			kept = append(kept, ms[i])
		}
	}
	if len(kept) == 0 {
		return level(ms[from:to])
	}
	return level(kept)
}

func level(ms []int64) int64 {
	if len(ms) > Window {
		ms = ms[len(ms)-Window:]
	}
	sorted := slices.Sorted(slices.Values(ms))
	return nearest(sorted, 3, 4)
}

func jumps(ms []int64) int {
	n := 0
	for i := 1; i < len(ms); i++ {
		if jump(ms[i-1], ms[i]) != 0 {
			n++
		}
	}
	return n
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

// StartupCost returns the nearest-rank p75 of the recorded fixed cost of starting one shard's step: the time its
// process took outside the first and last test event. ok is false when no shard recorded one.
func (f File) StartupCost() (time.Duration, bool) {
	if len(f.Startup) == 0 {
		return 0, false
	}
	ms := make([]int64, len(f.Startup))
	for i, s := range f.Startup {
		ms[i] = s.Milliseconds
	}
	slices.Sort(ms)
	return time.Duration(nearest(ms, 3, 4)) * time.Millisecond, true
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
// names, sorted. A unit marked NoCut is kept. A keep below 1 means DefaultKeepPlans; a file with no plan generation is left whole.
func (f *File) Prune(keep int) []string {
	if keep < 1 {
		keep = DefaultKeepPlans
	}
	if f.Plans == 0 {
		return nil
	}
	var gone []string
	for name, u := range f.Units {
		if u.Seen <= f.Plans-keep && !u.NoCut {
			gone = append(gone, name)
			delete(f.Units, name)
		}
	}
	slices.Sort(gone)
	return gone
}
