package playwright

import "slices"

func (l Listing) shared(named []string) []string {
	out := slices.Clone(named)
	alone := true
	for _, t := range l.Tests {
		switch {
		case slices.Contains(out, t.Project):
		case l.reach.needed[t.Project]:
			out = append(out, t.Project)
		default:
			alone = false
		}
	}
	if alone {
		return named
	}
	return out
}

func (l Listing) setup() []Test {
	return slices.DeleteFunc(slices.Clone(l.Tests), func(t Test) bool { return !l.reach.needed[t.Project] })
}

// Planned is the listing a plan of r runs: the tests the change reaches and, when there are any, the tests of the projects others depend on,
// because Playwright runs those with them.
func (r Reach) Planned() Listing {
	l := r.Listing
	if r.All || len(l.Tests) == 0 {
		return l
	}
	l.Tests = slices.Concat(r.setup, l.Tests)
	return l
}
