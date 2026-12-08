package ci

import (
	"fmt"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/split/gotest"
)

// Verdict is the result of checking the records of every shard against their plan. Complete is false when a
// unit ran in no shard or in two, a shard is missing or doubled, or a record does not match the plan.
type Verdict struct {
	Complete bool
	Passed   bool
	Problems []string
	Failed   []int
	Flaky    []int
	Kept     []int
	Retried  []int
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
			problem("shard %d: ran on another tree or with other flags: %s", r.Shard, strings.Join(d, "; "))
		}
		byShard[r.Shard]++
	}
	for i := range p.Shards {
		switch n := byShard[i]; {
		case n == 0:
			problem("shard %d: no record", i)
		case n > 1:
			problem("shard %d: %d different records: a retried job uploaded another result, so keep exactly one", i, n)
		}
	}
	ran := make([]gotest.Ran, len(records))
	for i, r := range records {
		ran[i] = r.Ran()
	}
	if err := gotest.CheckRan(p.Listing.gotest(), ran, p.Cut); err != nil {
		problem("%v", err)
	}
	for _, r := range records {
		switch {
		case r.Passed:
		case r.Accepted():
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
