package timing

import (
	"fmt"
	"slices"
)

// Merge unions timing files: identical samples (unit, run time, duration, verdict) count once, then the last N by run time are
// kept; plan generations and Seen take the largest, and Last the newest. The same inputs encode the same in any order. N is the largest keep.
func Merge(paths ...string) (File, error) {
	var m Merger
	for _, path := range paths {
		f, err := Read(path)
		if err != nil {
			return File{}, err
		}
		if err := m.Add(f); err != nil {
			return File{}, err
		}
	}
	return m.File(), nil
}

// MergeFiles merges parsed timing files as Merge does; the inputs may share their sample slices with the result.
func MergeFiles(files ...File) (File, error) {
	var m Merger
	for _, f := range files {
		if err := m.Add(f); err != nil {
			return File{}, err
		}
	}
	return m.File(), nil
}

// Merger merges timing files one at a time, so a caller holds one parsed input at once; File returns the result.
type Merger struct {
	out File
}

// Add folds f into the merge; f's sample slices may be reused, so f must not be used afterwards.
func (m *Merger) Add(f File) error {
	if m.out.Units == nil {
		m.out = File{Schema: Schema, Units: make(map[string]Unit, len(f.Units))}
	}
	out := &m.out
	if err := sameID("step", &out.Step, f.Step); err != nil {
		return err
	}
	if err := sameID("splitter", &out.Splitter, f.Splitter); err != nil {
		return err
	}
	out.Keep = max(out.Keep, f.Keep)
	out.Plans = max(out.Plans, f.Plans)
	out.Overhead = append(out.Overhead, f.Overhead...)
	out.Startup = append(out.Startup, f.Startup...)
	out.Machines = append(out.Machines, f.Machines...)
	for name, unit := range f.Units {
		acc, ok := out.Units[name]
		if !ok {
			out.Units[name] = unit
			continue
		}
		acc.Samples = append(acc.Samples, unit.Samples...)
		acc.Seen = max(acc.Seen, unit.Seen)
		acc.NoCut = acc.NoCut || unit.NoCut
		acc.Last = newest(acc.Last, unit.Last)
		out.Units[name] = acc
	}
	for pkg, cost := range f.Build {
		if out.Build == nil {
			out.Build = map[string]Cost{}
		}
		if prev, ok := out.Build[pkg]; ok {
			out.Build[pkg] = betterCost(prev, cost)
		} else {
			out.Build[pkg] = cost
		}
	}
	return nil
}

// File returns the merged file: each unit's samples ordered, deduplicated and cut to the largest keep.
func (m *Merger) File() File {
	out := m.out
	if out.Units == nil {
		out = File{Schema: Schema, Units: map[string]Unit{}}
	}
	if out.Keep <= 0 {
		out.Keep = DefaultKeep
	}
	keep := out.Keep
	for name, unit := range out.Units {
		slices.SortFunc(unit.Samples, compareSamples)
		unit.Samples = trimSamples(slices.CompactFunc(unit.Samples, func(a, b Sample) bool { return compareSamples(a, b) == 0 }), keep)
		unit.Last = unit.last()
		if len(unit.Samples) == 0 && !unit.NoCut && unit.Last == nil {
			delete(out.Units, name)
			continue
		}
		out.Units[name] = unit
	}
	if len(out.Build) == 0 {
		out.Build = nil
	}
	slices.SortFunc(out.Overhead, compareSamples)
	out.Overhead = trimSamples(slices.CompactFunc(out.Overhead, func(a, b Sample) bool { return compareSamples(a, b) == 0 }), keep)
	if len(out.Overhead) == 0 {
		out.Overhead = nil
	}
	slices.SortFunc(out.Startup, compareSamples)
	out.Startup = trimSamples(slices.CompactFunc(out.Startup, func(a, b Sample) bool { return compareSamples(a, b) == 0 }), keep)
	if len(out.Startup) == 0 {
		out.Startup = nil
	}
	out.Machines = canonMachines(out.Machines)
	return out
}

func sameID(label string, dst *string, src string) error {
	if src == "" || src == *dst {
		return nil
	}
	if *dst == "" {
		*dst = src
		return nil
	}
	lo, hi := *dst, src
	if hi < lo {
		lo, hi = hi, lo
	}
	return fmt.Errorf("%w: %s %q and %q", ErrConflict, label, lo, hi)
}
