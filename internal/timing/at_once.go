package timing

import (
	"math"
	"slices"
	"time"
)

// LikeNewest returns f as if every sample came from a machine that ran as many shards at once as the one of the newest sample: a
// unit keeps its samples of that kind, and one without any gets its others, scaled by what the units that have both show.
func (f File) LikeNewest() File {
	var last Sample
	kinds := map[int16]File{}
	for name, unit := range f.Units {
		for _, s := range unit.Samples {
			kind, ok := kinds[s.AtOnce]
			if !ok {
				kind = File{Units: map[string]Unit{}}
				kinds[s.AtOnce] = kind
			}
			kind.Units[name] = Unit{Samples: append(kind.Units[name].Samples, s)}
			if compareSamples(last, s) < 0 {
				last = s
			}
		}
	}
	if len(kinds) < 2 {
		return f
	}
	like, out := kinds[last.AtOnce], f
	out.Units = make(map[string]Unit, len(f.Units))
	for name, unit := range f.Units {
		unit.Last, unit.Samples = unit.last(), like.Units[name].Samples
		out.Units[name] = unit
	}
	for at, kind := range kinds {
		if at == last.AtOnce {
			continue
		}
		scale := like.over(kind)
		for name, unit := range kind.Units {
			if _, both := like.Units[name]; both {
				continue
			}
			for i := range unit.Samples {
				unit.Samples[i].Milliseconds = int64(math.Round(float64(unit.Samples[i].Milliseconds) * scale))
			}
			known := out.Units[name]
			known.Samples = append(known.Samples, unit.Samples...)
			out.Units[name] = known
		}
	}
	if same := slices.DeleteFunc(slices.Clone(f.Startup), func(s Sample) bool { return s.AtOnce != last.AtOnce }); len(same) > 0 {
		out.Startup = same
	}
	return out
}

func (f File) over(other File) float64 {
	var ours, theirs time.Duration
	for name := range other.Units {
		if took, both := f.Estimate(name); both {
			there, _ := other.Estimate(name)
			ours, theirs = ours+took, theirs+there
		}
	}
	if ours == 0 || theirs == 0 {
		return 1
	}
	return float64(ours) / float64(theirs)
}
