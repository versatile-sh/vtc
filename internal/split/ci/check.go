package ci

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/balance"
)

// Verdict is the result of checking the records of every shard against their plan. Complete is false when a
// unit ran in no shard or in two, a shard is missing or doubled, or a record does not match the plan.
type Verdict struct {
	Complete      bool
	Passed        bool
	Problems      []string
	Failed        []int
	Flaky         []int
	Kept          []int
	Retried       []int
	MissingShards []int
	Missing       []string
	Gone          []string
}

// OK reports whether the run is complete and every shard counts as passed.
func (v Verdict) OK() bool { return v.Complete && v.Passed }

// Check compares records with the plan whose file digest is planID: every shard exactly once, each with the plan's
// identity, and every planned unit run in exactly one shard. A byte-identical repeat counts once (Kept, Retried).
func Check(p Plan, planID string, all []Record) Verdict {
	v := Verdict{Complete: true, Passed: true}
	seenBytes := map[string]bool{}
	var records []Record
	for i, r := range all {
		data, err := r.Bytes()
		if err == nil && seenBytes[string(data)] {
			v.Retried = append(v.Retried, r.Shard)
			continue
		}
		seenBytes[string(data)] = true
		records = append(records, r)
		v.Kept = append(v.Kept, i)
	}
	problem := func(format string, args ...any) {
		v.Complete = false
		v.Problems = append(v.Problems, fmt.Sprintf(format, args...))
	}
	byShard := map[int]int{}
	for _, r := range records {
		switch {
		case r.Plan != planID:
			problem("shard %d: its record was made from another plan (%s, not %s)", r.Shard, r.Plan, planID)
		case r.Shard < 0 || r.Shard >= len(p.Shards) || r.Of != len(p.Shards):
			problem("shard %d of %d: the plan has %d shards", r.Shard, r.Of, len(p.Shards))
		case r.Task != p.Task:
			problem("shard %d: ran task %q, the plan is for %q", r.Shard, r.Task, p.Task)
		}
		if d := r.Identity.Diff(p.Identity); len(d) > 0 {
			problem("shard %d: ran on another commit, tree, toolchain or build environment, or with other flags: %s", r.Shard, strings.Join(d, "; "))
		}
		byShard[r.Shard]++
	}
	for i := range p.Shards {
		switch n := byShard[i]; {
		case n == 0:
			problem("shard %d: no record", i)
			v.MissingShards = append(v.MissingShards, i)
			v.Missing = append(v.Missing, p.Shards[i].Units...)
		case n > 1:
			problem("shard %d: %d different records: a retried job uploaded another result, or two jobs were given the same index, so keep exactly one", i, n)
		}
	}
	if p.NoPackages() {
		problem("%s", p.NoPackagesMessage())
	}
	missing, doubled, unexpected, gone := coverageLists(p, records)
	v.Gone = gone
	if err := balance.Problem(missing, doubled, unexpected); err != nil {
		problem("%v", err)
	}
	v.Missing = append(v.Missing, missing...)
	v.Missing = slices.Compact(slices.Sorted(slices.Values(v.Missing)))
	for _, r := range records {
		ok, _ := Accepted(p, r)
		switch {
		case r.Passed:
		case ok:
			v.Flaky = append(v.Flaky, r.Shard)
		default:
			v.Passed = false
			v.Failed = append(v.Failed, r.Shard)
		}
	}
	slices.Sort(v.Failed)
	slices.Sort(v.Flaky)
	slices.Sort(v.Retried)
	return v
}

// Contributors returns the indexes of the records whose results may be kept for later runs: of this plan, on its identity,
// passed without --flaky-pass, and the only record of their shard.
func Contributors(p Plan, planID string, records []Record) []int {
	byShard := map[int]int{}
	for _, r := range records {
		byShard[r.Shard]++
	}
	var out []int
	for i, r := range records {
		if r.Passed && r.Plan == planID && r.Task == p.Task && r.Shard >= 0 && r.Shard < len(p.Shards) && byShard[r.Shard] == 1 && len(r.Identity.Diff(p.Identity)) == 0 {
			out = append(out, i)
		}
	}
	return out
}

// Expected returns what shard i must report: its packages, and for each one the top-level tests it must run, or nil
// when the plan does not know them (a whole package under a -run or -skip flag).
func (p Plan) Expected(i int) map[string][]string {
	out := map[string][]string{}
	if i < 0 || i >= len(p.Shards) {
		return out
	}
	for _, u := range p.Shards[i].Units {
		pkg, test, isTest := strings.Cut(u, " ")
		switch {
		case isTest:
			if _, parent, _, isSub := splitUnit(u); isSub {
				test = parent
				if slices.Contains(out[pkg], test) {
					continue
				}
			}
			out[pkg] = append(out[pkg], test)
		case p.WholeTests:
			out[pkg] = slices.Clone(p.Listing.Tests[pkg])
			if out[pkg] == nil {
				out[pkg] = []string{}
			}
		default:
			out[pkg] = nil
		}
	}
	return out
}

// Coverage fails unless every shard reported exactly its planned packages and every planned top-level test ran in
// exactly one shard. A failed package owes no tests; a passed package with a TestMain that ran none skipped them.
func Coverage(p Plan, records []Record) error {
	missing, doubled, unexpected, _ := coverageLists(p, records)
	return balance.Problem(missing, doubled, unexpected)
}

// Unrun lists what shard r's plan owed that its record does not show: a package that reported nothing and each planned
// test that never ran in a package that reported. A failed package owes no tests; a passed TestMain package that ran none skipped them.
func Unrun(p Plan, r Record) (packages, tests []string) {
	want := p.Expected(r.Shard)
	results := map[string]string{}
	for _, res := range r.Packages {
		if _, dup := results[res.Name]; !dup {
			results[res.Name] = res.Result
		}
	}
	for _, pkg := range slices.Sorted(maps.Keys(want)) {
		res, reported := results[pkg]
		if !reported {
			packages = append(packages, pkg)
			continue
		}
		ran := testNames(r.Tests[pkg])
		if res == "fail" || res == "build-failed" || (res == "pass" && len(ran) == 0 && slices.Contains(p.TestMain, pkg)) {
			continue
		}
		for _, t := range want[pkg] {
			if !ran[t] {
				tests = append(tests, pkg+"."+t)
			}
		}
	}
	return packages, tests
}

func coverageLists(p Plan, records []Record) (missing, doubled, unexpected, gone []string) {
	seenPkg := map[string]int{}
	seenTest := map[string]int{}
	skipped := map[string]bool{}
	ranTests := map[string]bool{}
	for _, r := range records {
		want := p.Expected(r.Shard)
		results := map[string]string{}
		for _, res := range r.Packages {
			if _, dup := results[res.Name]; dup {
				continue
			}
			results[res.Name] = res.Result
			seenPkg[res.Name]++
			if _, ok := want[res.Name]; !ok {
				unexpected = append(unexpected, res.Name)
			}
		}
		for _, pkg := range slices.Sorted(maps.Keys(want)) {
			res, reported := results[pkg]
			if !reported {
				missing = append(missing, pkg)
				continue
			}
			ran := testNames(r.Tests[pkg])
			for name := range ran {
				seenTest[pkg+"."+name]++
			}
			if len(ran) > 0 {
				ranTests[pkg] = true
			}
			tests := want[pkg]
			switch {
			case res == "fail" || res == "build-failed":
				continue
			case res == "pass" && len(ran) == 0 && slices.Contains(p.TestMain, pkg):
				skipped[pkg] = true
				for _, t := range tests {
					seenTest[pkg+"."+t]++
				}
				continue
			}
			if tests == nil {
				continue
			}
			for _, t := range tests {
				if !ran[t] {
					missing = append(missing, pkg+"."+t)
				}
			}
			for name := range ran {
				if !slices.Contains(tests, name) {
					unexpected = append(unexpected, pkg+"."+name)
				}
			}
		}
	}
	for _, pkg := range p.Listing.Packages {
		if !slices.Contains(p.Cut, pkg) && seenPkg[pkg] > 1 {
			doubled = append(doubled, pkg)
		}
	}
	for pkg := range skipped {
		if ranTests[pkg] {
			missing = append(missing, pkg+" (its TestMain skipped m.Run in one shard and ran tests in another)")
		}
	}
	for id, n := range seenTest {
		if n > 1 && !p.splitParent(id) {
			doubled = append(doubled, id)
		}
	}
	subMissing, subDoubled, subUnexpected, subGone := subtestCoverage(p, records)
	missing = slices.Compact(slices.Sorted(slices.Values(append(missing, subMissing...))))
	unexpected = slices.Compact(slices.Sorted(slices.Values(append(unexpected, subUnexpected...))))
	doubled = append(doubled, subDoubled...)
	return missing, doubled, unexpected, slices.Sorted(slices.Values(subGone))
}

// Accepted reports whether shard r counts as passed, and why not: it passed, or it opted into --flaky-pass, every
// failed package reported every planned test, and each failure is a test labelled flaky or passes-alone.
func Accepted(p Plan, r Record) (bool, string) {
	if r.Passed {
		return true, ""
	}
	if !r.FlakyPass {
		return false, "the shard failed"
	}
	if !FlakyOnly(r.Flaky) {
		return false, "a failure was not labelled flaky or passes-alone"
	}
	labelled := map[string]bool{}
	for _, it := range r.Flaky.Tests {
		labelled[it.Package+"."+it.Name] = true
	}
	want := p.Expected(r.Shard)
	for _, pkg := range r.Died {
		if _, ok := want[pkg]; ok {
			return false, fmt.Sprintf("package %s died (panic, fatal error, os.Exit or a signal), which ends the binary", pkg)
		}
	}
	failedTests := map[string]int{}
	for _, f := range r.Failed {
		if pkg, ok := packageOf(f, want); ok {
			failedTests[pkg]++
			if !labelled[f] {
				return false, fmt.Sprintf("%s failed and was not rerun", f)
			}
		}
	}
	for _, res := range r.Packages {
		if res.Result == "pass" || res.Result == "skip" {
			continue
		}
		if failedTests[res.Name] == 0 {
			return false, fmt.Sprintf("package %s failed with no failing test (TestMain, init or the binary itself)", res.Name)
		}
		if slices.Contains(p.TestMain, res.Name) && r.Reran[res.Name] != "pass" {
			return false, fmt.Sprintf("package %s has a TestMain and did not pass when rerun whole, so its failure may not be the flaky test's", res.Name)
		}
		tests := want[res.Name]
		if tests == nil {
			return false, fmt.Sprintf("package %s failed and its tests are not known, so a test that never ran cannot be ruled out", res.Name)
		}
		ran := testNames(r.Tests[res.Name])
		for _, t := range tests {
			if !ran[t] {
				return false, fmt.Sprintf("package %s died before %s reported (panic, kill or timeout)", res.Name, t)
			}
		}
	}
	return true, ""
}

func packageOf(failed string, want map[string][]string) (string, bool) {
	best := ""
	for pkg := range want {
		if strings.HasPrefix(failed, pkg+".") && len(pkg) > len(best) {
			best = pkg
		}
	}
	return best, best != ""
}
