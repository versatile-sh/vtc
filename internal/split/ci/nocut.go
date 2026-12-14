package ci

import (
	"maps"
	"slices"
	"strings"
)

// OwnedSteps maps each step of a shard that exited 1 with only cut parents failing in its own stream to those units.
// ok is false when any other step exited non-zero, or none did, so nothing may be released.
func OwnedSteps(p Plan, streams [][]byte, exits []int) (owned map[int][]string, ok bool) {
	if len(streams) != len(exits) {
		return nil, false
	}
	owned = map[int][]string{}
	for k, code := range exits {
		if code == 0 {
			continue
		}
		if code != 1 || streams[k] == nil {
			return nil, false
		}
		st, err := ReadStream(streams[k])
		if err != nil || len(st.Died) > 0 {
			return nil, false
		}
		units := st.ParentOnlyFailures(p)
		covered := map[string]bool{}
		for _, u := range units {
			pkg, _, _ := strings.Cut(u, " ")
			covered[pkg] = true
		}
		for _, r := range st.Packages {
			if r.Result != "pass" && r.Result != "skip" && !covered[r.Name] {
				return nil, false
			}
		}
		if len(units) == 0 {
			return nil, false
		}
		owned[k] = units
	}
	return owned, len(owned) > 0
}

// OwnedUnits returns the sorted units of every step in owned.
func OwnedUnits(owned map[int][]string) []string {
	set := map[string]bool{}
	for _, units := range owned {
		for _, u := range units {
			set[u] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// Forgive sets to 0 the exit code of each owned step whose units were all released.
func Forgive(owned map[int][]string, released []string, exits []int) {
	for k, units := range owned {
		if k < len(exits) && !slices.ContainsFunc(units, func(u string) bool { return !slices.Contains(released, u) }) {
			exits[k] = 0
		}
	}
}

// ReleasedEvents returns data, a shard's go test -json stream, with the failures of the released units turned into passes
// as Resolve and Released do; the reports of check read it. With nothing released it returns data.
func ReleasedEvents(data []byte, released []string) []byte {
	if len(released) == 0 {
		return data
	}
	st, err := ReadStream(data)
	if err != nil {
		return data
	}
	st.Resolve(released)
	return st.Released(data)
}
