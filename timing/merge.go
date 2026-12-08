package timing

import (
	"fmt"
	"slices"
)

// Merge unions timing files: identical samples (unit, run time, duration, verdict) count once, then the last N by run time are
// kept; plan generations and Seen take the largest. The same inputs encode the same in any order. N is the largest keep.
func Merge(paths ...string) (File, error) {
	files := make([]File, 0, len(paths))
	keep := 0
	for _, path := range paths {
		f, err := Read(path)
		if err != nil {
			return File{}, err
		}
		files = append(files, f)
		if f.Keep > keep {
			keep = f.Keep
		}
	}
	if keep <= 0 {
		keep = DefaultKeep
	}
	out := File{Schema: Schema, Keep: keep, Units: map[string]Unit{}}
	for i := range files {
		if err := sameID("step", &out.Step, files[i].Step); err != nil {
			return File{}, err
		}
		if err := sameID("splitter", &out.Splitter, files[i].Splitter); err != nil {
			return File{}, err
		}
		out.Plans = max(out.Plans, files[i].Plans)
		out.Overhead = append(out.Overhead, files[i].Overhead...)
		for name, unit := range files[i].Units {
			acc := out.Units[name]
			acc.Samples = append(acc.Samples, unit.Samples...)
			acc.Seen = max(acc.Seen, unit.Seen)
			out.Units[name] = acc
		}
		for pkg, cost := range files[i].Build {
			if out.Build == nil {
				out.Build = map[string]Cost{}
			}
			if prev, ok := out.Build[pkg]; ok {
				out.Build[pkg] = betterCost(prev, cost)
			} else {
				out.Build[pkg] = cost
			}
		}
	}
	for name, unit := range out.Units {
		slices.SortFunc(unit.Samples, compareSamples)
		unit.Samples = trimSamples(slices.CompactFunc(unit.Samples, func(a, b Sample) bool { return compareSamples(a, b) == 0 }), keep)
		if len(unit.Samples) == 0 {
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
	return out, nil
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
