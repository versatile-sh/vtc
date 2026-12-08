package jest

import (
	"maps"
	"slices"

	"github.com/versatile-sh/shinsoku/balance"
)

// Check proves that every file, and every test of a cut file, ran exactly once across the reports of all shards.
// A reported file or test the plan never held is unexpected, and so is a file in now that the plan did not list.
func (p Plan) Check(reports []Results, now []string) error {
	listed := make(map[string]bool, len(p.Files))
	for _, f := range p.Files {
		listed[f] = true
	}
	files := map[string]int{}
	ran := map[string]map[string]int{}
	skipped := map[string]map[string]int{}
	for _, rep := range reports {
		for _, f := range rep.Files {
			files[f.Path]++
			if _, cut := p.Cut[f.Path]; !cut {
				continue
			}
			if ran[f.Path] == nil {
				ran[f.Path], skipped[f.Path] = map[string]int{}, map[string]int{}
			}
			for _, t := range f.Tests {
				if t.Status == StatusPending || t.Status == StatusTodo {
					skipped[f.Path][t.Name]++
				} else {
					ran[f.Path][t.Name]++
				}
			}
		}
	}
	var missing, doubled, unexpected []string
	for _, f := range p.Files {
		names, cut := p.Cut[f]
		if !cut {
			switch n := files[f]; {
			case n == 0:
				missing = append(missing, f)
			case n > 1:
				doubled = append(doubled, f)
			}
			continue
		}
		pieces := files[f]
		planned := map[string]bool{}
		for _, name := range names {
			planned[name] = true
			id := TestID(f, name)
			switch n := ran[f][name]; {
			case n == 1:
			case n > 1:
				doubled = append(doubled, id)
			case skipped[f][name] != len(p.pieces(f)) || pieces != len(p.pieces(f)):
				missing = append(missing, id)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(ran[f])) {
			if !planned[name] {
				unexpected = append(unexpected, TestID(f, name))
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
