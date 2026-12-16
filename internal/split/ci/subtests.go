package ci

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

// SubtestFloor is the shortest top-level test whose first-level subtests a shard records, so that a later plan can cut it.
const SubtestFloor = 5 * time.Second

const (
	minSubtests  = 2
	splitShare   = 4
	remainderSep = "/"
)

func testUnits(pkg, test string, subs []string) []string {
	if len(subs) == 0 {
		return []string{pkg + " " + test}
	}
	out := make([]string, 0, len(subs)+1)
	for _, s := range subs {
		out = append(out, pkg+" "+test+"/"+s)
	}
	return append(out, pkg+" "+test+remainderSep)
}

func (p Plan) testUnits(pkg, test string) []string {
	return testUnits(pkg, test, p.Subtests[pkg][test])
}

func splitUnit(u string) (pkg, test, sub string, isSub bool) {
	pkg, rest, ok := strings.Cut(u, " ")
	if !ok {
		return pkg, "", "", false
	}
	test, sub, isSub = strings.Cut(rest, "/")
	return pkg, test, sub, isSub
}

func (l layouter) setup(u string) time.Duration {
	pkg, test, sub, isSub := splitUnit(u)
	if !isSub || sub == "" {
		return 0
	}
	d, _ := l.est.predict(pkg + " " + test + remainderSep)
	return d
}

func (l layouter) freeze() map[string]map[string][]string {
	found := map[string]map[string][]string{}
	for key, unit := range l.in.Times.Units {
		pkg, test, sub, isSub := splitUnit(key)
		if !isSub || sub == "" || unit.Seen < l.in.Times.Plans-1 {
			continue
		}
		if found[pkg] == nil {
			found[pkg] = map[string][]string{}
		}
		found[pkg][test] = append(found[pkg][test], sub)
	}
	var total time.Duration
	for _, p := range l.pkgs {
		d, _ := l.est.estimate(p)
		total += d
	}
	floor := total / time.Duration(l.in.Shards) / splitShare
	out := map[string]map[string][]string{}
	for _, pkg := range l.pkgs {
		for _, test := range l.tests[pkg] {
			subs := found[pkg][test]
			if l.noCut(pkg, test) || len(subs) < minSubtests {
				continue
			}
			if subs = cutSet(subs); len(subs) < minSubtests {
				continue
			}
			var sum time.Duration
			for _, s := range subs {
				d, _ := l.est.predict(pkg + " " + test + "/" + s)
				sum += d
			}
			rem, _ := l.est.predict(pkg + " " + test + remainderSep)
			if sum+rem <= floor || len(strings.Join(subs, "|"))+len(test)+8*len(subs) > gotest.PatternBudget {
				continue
			}
			if out[pkg] == nil {
				out[pkg] = map[string][]string{}
			}
			out[pkg][test] = subs
		}
	}
	return out
}

func (l layouter) named(pkg string) bool {
	return slices.ContainsFunc(l.in.NoCut, func(pat string) bool {
		if !strings.Contains(pat, "/") {
			return false
		}
		ok, _ := path.Match(pat, pkg)
		return ok
	})
}

func (l layouter) noCut(pkg, test string) bool {
	if l.in.Times.Units[pkg+" "+test].NoCut {
		return true
	}
	return slices.ContainsFunc(l.in.NoCut, func(pat string) bool {
		a, _ := path.Match(pat, pkg+" "+test)
		b, _ := path.Match(pat, test)
		return a || b
	})
}

func (l layouter) subtestsOf(cut []string) map[string]map[string][]string {
	var out map[string]map[string][]string
	for _, pkg := range cut {
		if len(l.subs[pkg]) == 0 {
			continue
		}
		if out == nil {
			out = map[string]map[string][]string{}
		}
		out[pkg] = l.subs[pkg]
	}
	return out
}

func (p Plan) splitParents(shard int) map[string]map[string][]string {
	out := map[string]map[string][]string{}
	for _, u := range p.Shards[shard].Units {
		pkg, test, sub, isSub := splitUnit(u)
		if !isSub {
			continue
		}
		if out[pkg] == nil {
			out[pkg] = map[string][]string{}
		}
		out[pkg][test] = append(out[pkg][test], sub)
	}
	return out
}

func (p Plan) hasSubtestUnits(shard int) bool {
	return slices.ContainsFunc(p.Shards[shard].Units, func(u string) bool { _, _, _, ok := splitUnit(u); return ok })
}

func (p Plan) subtestInvocations(shard int, pkg string, parents map[string][]string) []Invocation {
	var out []Invocation
	for _, test := range slices.Sorted(maps.Keys(parents)) {
		held := parents[test]
		slices.Sort(held)
		if !slices.Contains(held, "") {
			byParent := map[string][]string{}
			for _, u := range held {
				byParent[parentOf(u)] = append(byParent[parentOf(u)], u)
			}
			for _, par := range slices.Sorted(maps.Keys(byParent)) {
				inv := Invocation{Packages: []string{pkg}, Run: gotest.SubtestPattern(test, byParent[par])}
				for _, u := range byParent[par] {
					inv.Tests = append(inv.Tests, test+"/"+u)
				}
				out = append(out, inv)
			}
			continue
		}
		out = append(out, remainderInvocations(pkg, test, p.Subtests[pkg][test], held)...)
	}
	slices.SortStableFunc(out, func(a, b Invocation) int { return cmp.Compare(invocationKey(a), invocationKey(b)) })
	return out
}

func invocationKey(inv Invocation) string {
	if len(inv.Tests) > 0 {
		return inv.Tests[0]
	}
	return inv.Run
}

func remainderInvocations(pkg, test string, frozen, held []string) []Invocation {
	isHeld := map[string]bool{}
	for _, u := range held {
		isHeld[u] = true
	}
	kids := map[string][]string{}
	internal := map[string]bool{"": true}
	listed := map[string]bool{}
	for _, u := range frozen {
		for p := u; p != "" && !listed[p]; p = parentOf(p) {
			listed[p] = true
			par := parentOf(p)
			kids[par] = append(kids[par], p)
			if par != "" {
				internal[par] = true
			}
		}
	}
	var out []Invocation
	for _, n := range slices.Sorted(maps.Keys(internal)) {
		var skip, tests []string
		for _, k := range kids[n] {
			if internal[k] || !isHeld[k] {
				skip = append(skip, k)
			} else {
				tests = append(tests, test+"/"+k)
			}
		}
		slices.Sort(skip)
		inv := Invocation{Packages: []string{pkg}, Tests: tests}
		if n == "" {
			inv.Run = gotest.RunPattern([]string{test})
			inv.Tests = append([]string{test + "/"}, tests...)
		} else {
			inv.Run = gotest.SubtestPattern(test, []string{n})
		}
		if len(skip) > 0 {
			inv.Skip = gotest.SubtestPattern(test, skip)
		}
		out = append(out, inv)
	}
	return out
}

func (p Plan) splitParent(id string) bool {
	for pkg, tests := range p.Subtests {
		for test := range tests {
			if id == pkg+"."+test {
				return true
			}
		}
	}
	return false
}

func subtestCoverage(p Plan, records []Record) (missing, doubled, unexpected, gone []string) {
	seen := map[string]int{}
	for _, r := range records {
		if r.Shard < 0 || r.Shard >= len(p.Shards) {
			continue
		}
		results := map[string]string{}
		for _, res := range r.Packages {
			if _, dup := results[res.Name]; !dup {
				results[res.Name] = res.Result
			}
		}
		for pkg, tests := range p.splitParents(r.Shard) {
			res, reported := results[pkg]
			if !reported {
				continue
			}
			failed := res == "fail" || res == "build-failed"
			ran := map[string]bool{}
			for _, sr := range r.Subtests[pkg] {
				ran[sr.Name] = true
			}
			parent := map[string]string{}
			for _, tr := range r.Tests[pkg] {
				parent[tr.Name] = tr.Result
			}
			for test, held := range tests {
				frozen := p.Subtests[pkg][test]
				remainder := slices.Contains(held, "")
				anyRan := false
				for name := range ran {
					sub, ok := strings.CutPrefix(name, test+"/")
					switch {
					case !ok:
						continue
					case slices.Contains(held, sub), remainder && !slices.Contains(frozen, sub):
						seen[pkg+"."+name]++
						anyRan = true
					default:
						unexpected = append(unexpected, pkg+"."+name)
					}
				}
				if failed {
					continue
				}
				planned := 0
				for _, sub := range held {
					if sub == "" {
						continue
					}
					planned++
					if !ran[test+"/"+sub] {
						gone = append(gone, pkg+"."+test+"/"+sub)
					}
				}
				if planned > 0 && !anyRan && parent[test] != "" && parent[test] != "skip" {
					missing = append(missing, pkg+"."+test+" (none of its "+strconv.Itoa(planned)+" planned subtests ran)")
				}
			}
		}
	}
	for id, n := range seen {
		if n > 1 {
			doubled = append(doubled, id)
		}
	}
	return missing, doubled, unexpected, gone
}
