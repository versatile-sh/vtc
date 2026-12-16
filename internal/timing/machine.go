package timing

import (
	"cmp"
	"math"
	"slices"
	"time"
)

const maxMachines = 64

// Machine is what one shard showed of the machine it ran on: its cores, the packages go test ran side by side on it, the
// summed time of its packages and the CPU its commands used, their build included.
type Machine struct {
	Cores      int       `json:"cores"`
	SideBySide int       `json:"side_by_side"`
	TestsMS    int64     `json:"tests_ms"`
	CPUMS      int64     `json:"cpu_ms"`
	At         time.Time `json:"at"`
	Gen        int       `json:"gen,omitempty"`
}

// Places returns how many packages count as running side by side on one machine, from the shards of the newest plan: the
// packages go test ran at once, or fewer when the recorded CPU would not fit the cores. ok is false with no record.
func (f File) Places() (float64, bool) {
	var newest []Machine
	for _, m := range f.Machines {
		if m.Cores < 1 || m.SideBySide < 1 || m.TestsMS <= 0 || m.CPUMS < 0 {
			continue
		}
		if len(newest) > 0 && m.Gen > newest[0].Gen {
			newest = newest[:0]
		}
		if len(newest) == 0 || m.Gen == newest[0].Gen {
			newest = append(newest, m)
		}
	}
	if len(newest) == 0 {
		return 0, false
	}
	side, cores := newest[0].SideBySide, newest[0].Cores
	var tests, cpu int64
	for _, m := range newest {
		side, cores = min(side, m.SideBySide), min(cores, m.Cores)
		tests, cpu = tests+m.TestsMS, cpu+m.CPUMS
	}
	return PlacesOf(side, cores, time.Duration(tests)*time.Millisecond, time.Duration(cpu)*time.Millisecond), true
}

// PlacesOf returns the packages that count as running side by side on cores cores when side run at once and their summed
// time tests came with cpu of CPU, between 1 and side and rounded to a tenth.
func PlacesOf(side, cores int, tests, cpu time.Duration) float64 {
	places := float64(side)
	if cpu > 0 && tests > 0 {
		places = min(places, float64(cores)*tests.Seconds()/cpu.Seconds())
	}
	return math.Round(max(places, 1)*10) / 10
}

func compareMachines(a, b Machine) int {
	return cmp.Or(cmp.Compare(a.Gen, b.Gen), a.At.Compare(b.At), cmp.Compare(a.Cores, b.Cores), cmp.Compare(a.SideBySide, b.SideBySide),
		cmp.Compare(a.TestsMS, b.TestsMS), cmp.Compare(a.CPUMS, b.CPUMS))
}

func canonMachines(in []Machine) []Machine {
	out := slices.Clone(in)
	for i := range out {
		out[i].At = out[i].At.UTC()
	}
	slices.SortFunc(out, compareMachines)
	out = slices.CompactFunc(out, func(a, b Machine) bool { return compareMachines(a, b) == 0 })
	if len(out) == 0 {
		return nil
	}
	last := out[len(out)-1].Gen
	out = slices.DeleteFunc(out, func(m Machine) bool { return m.Gen != last })
	return out[max(0, len(out)-maxMachines):]
}
