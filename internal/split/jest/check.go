package jest

import (
	"maps"
	"slices"

	"github.com/versatile-sh/vtc/internal/balance"
)

// Check proves every file ran once per project that lists it, every group of a cut file reported and no test ran twice; a crashed group is an empty Results.
// Tests of a cut file are not demanded by name: the last group runs what the others do not name.
func (p Plan) Check(reports []Results, now []string) error {
	listed := make(map[string]bool, len(p.Files))
	for _, f := range p.Files {
		listed[f] = true
	}
	files := map[string]int{}
	ran := map[string]map[string]int{}
	defined := map[string]map[string]int{}
	for _, rep := range reports {
		for _, f := range rep.Files {
			files[f.Path]++
			if _, cut := p.Cut[f.Path]; !cut {
				continue
			}
			if ran[f.Path] == nil {
				ran[f.Path] = map[string]int{}
			}
			if defined[f.Path] == nil {
				defined[f.Path] = map[string]int{}
			}
			seen := map[string]int{}
			for _, t := range f.Tests {
				seen[t.Name]++
				if t.Status != StatusPending && t.Status != StatusTodo {
					ran[f.Path][t.Name]++
				}
			}
			for name, n := range seen {
				defined[f.Path][name] = max(defined[f.Path][name], n)
			}
		}
	}
	var missing, doubled, unexpected []string
	for _, f := range p.Files {
		_, cut := p.Cut[f]
		if !cut {
			want := max(1, p.Repeats[f])
			switch n := files[f]; {
			case n < want:
				missing = append(missing, f)
			case n > want:
				doubled = append(doubled, f)
			}
			continue
		}
		pieces := len(p.pieces(f))
		switch n := files[f]; {
		case n < pieces:
			missing = append(missing, f)
		case n > pieces:
			doubled = append(doubled, f)
		}
		for _, name := range slices.Sorted(maps.Keys(ran[f])) {
			if ran[f][name] > defined[f][name] {
				doubled = append(doubled, TestID(f, name))
			}
		}
	}
	for path := range files {
		if !listed[path] {
			unexpected = append(unexpected, path)
		}
	}
	for _, path := range now {
		if !listed[path] && files[path] == 0 {
			unexpected = append(unexpected, path)
		}
	}
	return balance.Problem(missing, doubled, slices.Compact(slices.Sorted(slices.Values(unexpected))))
}

func (p Plan) pieces(file string) []Unit {
	var out []Unit
	for _, s := range p.Shards {
		for _, u := range s.Units {
			if u.File == file {
				out = append(out, u)
			}
		}
	}
	return out
}
