package spec

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// ShardInput is one record folder given to the check: its Name as the user wrote it, the record and the results file, or Err when
// they cannot be read.
type ShardInput struct {
	Name    string
	Record  Record
	Results []byte
	Err     error
}

// ShardVerdict is one shard as the check saw it; Failed counts its failed tests and Broken, the specs that failed outside a test.
type ShardVerdict struct {
	Index    int
	Specs    int
	Tests    int
	Failed   int
	Broken   int
	Wall     time.Duration
	ExitCode int

	stopped bool
}

func (s ShardVerdict) onlyTests() bool {
	return s.ExitCode != 0 && s.Failed > 0 && s.Broken == 0
}

func (s ShardVerdict) failure(explained bool) string {
	switch {
	case s.stopped && s.Failed == 0:
		return ""
	case s.ExitCode != 0 && s.Failed == 0 && !explained:
		return fmt.Sprintf("shard %d exited %d and names no failed test (fix: read its log)", s.Index, s.ExitCode)
	case s.ExitCode != 0:
		return fmt.Sprintf("shard %d exited %d", s.Index, s.ExitCode)
	case s.Failed > 0:
		return fmt.Sprintf("shard %d exited 0 with failed tests (fix: run the shard again with vtc)", s.Index)
	}
	return ""
}

// Verdict is the check of a split: Incomplete says why it is not proven that every spec ran exactly once, Failures which shards failed, Over
// which limits broke and Within which let tests pass. Carried counts the specs of an earlier attempt, Replaced the folders that do not count.
type Verdict struct {
	Task       string
	Planned    int
	Carried    int
	Replaced   []string
	Incomplete []string
	Failures   []string
	Over       []string
	Within     []string
	Shards     []ShardVerdict
	Specs      []SpecResult
	Passed     int
	Failed     int
	Skipped    int
	Flaky      int
}

// OK reports whether every spec ran exactly once and nothing failed that the plan does not allow.
func (v Verdict) OK() bool { return len(v.Incomplete) == 0 && len(v.Failures) == 0 && len(v.Over) == 0 }

func (v *Verdict) incomplete(format string, args ...any) {
	v.Incomplete = append(v.Incomplete, fmt.Sprintf(format, args...))
}

// Check proves, from the records and results of its shards, that every spec of the plan with this id ran exactly once. Of the attempts at
// one shard the last one counts.
func (p Plan) Check(id string, shards []ShardInput) Verdict {
	shards, replaced := p.latest(id, shards)
	v := Verdict{Task: p.Task, Planned: len(p.Specs), Replaced: replaced}
	ran, idle := make([][]string, len(p.Shards)), make([][]string, len(p.Shards))
	seen := make([]bool, len(p.Shards))
	allowed := make([]bool, 0, len(shards))
	version := ""
	for _, in := range shards {
		if in.Err != nil {
			v.incomplete("%s holds no readable record: %v", in.Name, in.Err)
			continue
		}
		if why, fix := p.refuses(id, in, seen); why != "" {
			v.incomplete("%s (fix: %s)", why, fix)
			continue
		}
		rec := in.Record
		seen[rec.Shard] = true
		if rec.RunnerVersion != "" && version != "" && rec.RunnerVersion != version {
			v.incomplete("shard %d ran version %s of the runner and another shard %s (fix: install from one lockfile on every job)", rec.Shard, rec.RunnerVersion, version)
		}
		if version == "" {
			version = rec.RunnerVersion
		}
		one := ShardVerdict{Index: rec.Shard, Wall: time.Duration(rec.WallMS) * time.Millisecond, ExitCode: rec.ExitCode}
		told := len(v.Incomplete)
		if !rec.Empty {
			ran[rec.Shard], idle[rec.Shard] = v.read(in, &one)
		}
		if why := one.failure(len(v.Incomplete) > told); why != "" {
			v.Failures, allowed = append(v.Failures, why), append(allowed, one.onlyTests())
		}
		v.Shards = append(v.Shards, one)
	}
	for i, ok := range seen {
		if !ok {
			v.incomplete("shard %d has no record (fix: run vtc spec test --shard %d and give its folder to the check)", i, i)
		}
	}
	for i, s := range p.Shards {
		foreign := without(ran[i], s.Specs)
		what := fmt.Sprintf("shard %d: %s", i, foreignTo(foreign))
		if len(foreign) > 0 && !slices.ContainsFunc(v.Incomplete, func(told string) bool { return strings.HasPrefix(told, what) }) {
			v.incomplete("%s (fix: make command run only the specs it is given)", what)
		}
		if foreign := without(idle[i], s.Specs); len(foreign) > 0 {
			v.incomplete("shard %d says it did not run %s, which it was not given (fix: run the shard again with vtc)", i, several(foreign))
			idle[i] = without(idle[i], foreign)
		}
	}
	if err := CheckRan(without(p.Listed(), slices.Concat(idle...)), ran); err != nil {
		v.incomplete("%v (fix: read the log of each shard; make command run the specs it is given and no other, and leave a spec with no test out of files or list)", err)
	}
	slices.SortFunc(v.Shards, func(a, b ShardVerdict) int { return a.Index - b.Index })
	v.Specs = sortedSpecs(v.Specs)
	broken := 0
	for _, s := range v.Shards {
		broken += s.Broken
	}
	if v.within(p, maxFailed, "failed", v.Failed-broken) {
		i := -1
		v.Failures = slices.DeleteFunc(v.Failures, func(string) bool { i++; return allowed[i] })
	}
	v.within(p, maxFlaky, "flaky", v.Flaky)
	return v
}

func (p Plan) latest(id string, shards []ShardInput) (counts []ShardInput, replaced []string) {
	ofPlan := func(in ShardInput) bool { return in.Err == nil && in.Record.Plan == id && in.Record.Run == p.Run }
	last, of := 0, make(map[int]int, len(p.Shards))
	for _, in := range shards {
		if rec := in.Record; ofPlan(in) {
			last, of[rec.Shard] = max(last, rec.Attempt), max(of[rec.Shard], rec.Attempt)
		}
	}
	old := func(in ShardInput) bool {
		switch attempt := in.Record.Attempt; {
		case in.Err != nil:
			return last > 1 && len(of) == len(p.Shards)
		case ofPlan(in):
			return attempt > 0 && attempt < of[in.Record.Shard]
		default:
			return attempt > 0 && attempt < last
		}
	}
	for _, in := range shards {
		if old(in) {
			replaced = append(replaced, in.Name)
		}
	}
	return slices.DeleteFunc(slices.Clone(shards), old), replaced
}

func (v *Verdict) within(p Plan, option, what string, count int) bool {
	vals, set := p.Options[option]
	if !set {
		return false
	}
	most, _ := number(vals)
	tests := fmt.Sprintf("%d %s test", count, what)
	if count != 1 {
		tests += "s"
	}
	if count > most {
		v.Over = append(v.Over, fmt.Sprintf("%s, over the limit of %d that %s sets (fix: make them pass; the lines below name each one)", tests, most, option))
		return false
	}
	if count > 0 {
		v.Within = append(v.Within, fmt.Sprintf("%s, within the limit of %d that %s sets", tests, most, option))
	}
	return true
}

func (p Plan) refuses(id string, in ShardInput, seen []bool) (why, fix string) {
	rec := in.Record
	switch {
	case rec.Plan != id || rec.Run != p.Run || rec.Task != p.Task || rec.Splitter != p.Splitter || rec.Of != len(p.Shards):
		return fmt.Sprintf("%s ran another plan, %s and not %s", in.Name, rec.Plan, id), "give the check the plan its shards ran"
	case rec.Shard < 0 || rec.Shard >= len(p.Shards):
		return fmt.Sprintf("%s is shard %d of a plan with %d", in.Name, rec.Shard, len(p.Shards)), "run the shard again"
	case seen[rec.Shard]:
		return fmt.Sprintf("%s is a second record of shard %d", in.Name, rec.Shard), "give one folder per shard"
	case rec.ListingDigest != p.ListingDigest:
		return fmt.Sprintf("shard %d saw other specs than the plan", rec.Shard), "check out the planned commit on every job"
	case rec.Empty != (len(p.Shards[rec.Shard].Specs) == 0):
		return fmt.Sprintf("the record of shard %d and the plan disagree on whether it has specs", rec.Shard), "run the shard again"
	}
	return "", ""
}

func (in ShardInput) read() (got Results, why string) {
	shard := in.Record.Shard
	if len(in.Results) == 0 {
		return Results{}, fmt.Sprintf("shard %d wrote no results (fix: read its log)", shard)
	}
	if SHA256(in.Results) != in.Record.ResultsSHA256 {
		return Results{}, fmt.Sprintf("the results of shard %d are not the ones its record names (fix: keep the folder as the shard wrote it)", shard)
	}
	got, err := ReadResults(in.Results)
	if err != nil {
		return Results{}, fmt.Sprintf("shard %d: %v", shard, err)
	}
	return got, ""
}

func (v *Verdict) read(in ShardInput, one *ShardVerdict) (ran, idle []string) {
	shard := in.Record.Shard
	got, why := in.read()
	if why != "" {
		v.incomplete("%s", why)
		return nil, nil
	}
	for _, p := range got.Problems {
		v.incomplete("shard %d: %s", shard, p)
	}
	if got.NotRun != nil {
		v.incomplete("shard %d %s (fix: %s)", shard, got.NotRun, got.NotRun.fix())
		idle, one.stopped = got.NotRun.Specs, true
	}
	failed := v.Failed
	for _, s := range got.Specs {
		v.count(s)
		one.Tests += len(s.Tests)
		if s.Error != "" {
			one.Broken++
		}
	}
	one.Specs, one.Failed = len(got.Specs), v.Failed-failed
	return got.Paths(), idle
}

func (v *Verdict) count(s SpecResult) {
	v.Specs = append(v.Specs, s)
	if s.FromAttempt > 0 {
		v.Carried++
	}
	if s.Error != "" {
		v.Failed++
	}
	for _, t := range s.Tests {
		switch {
		case t.Result == Fail:
			v.Failed++
		case t.Result == Skip:
			v.Skipped++
		default:
			v.Passed++
		}
		if t.Flaky() {
			v.Flaky++
		}
	}
}

// Earlier says what the earlier attempts at the shards left to this check: the specs that did not run again and the folders not read.
func (v Verdict) Earlier() []string {
	var out []string
	switch v.Carried {
	case 0:
	case 1:
		out = append(out, "1 spec passed in an earlier attempt at its shard and did not run again")
	default:
		out = append(out, fmt.Sprintf("%d specs passed in an earlier attempt at their shard and did not run again", v.Carried))
	}
	switch n := len(v.Replaced); n {
	case 0:
	case 1:
		out = append(out, "1 folder of an earlier attempt does not count, because a later one replaced it: "+v.Replaced[0])
	default:
		out = append(out, fmt.Sprintf("%d folders of earlier attempts do not count, because later ones replaced them: %s", n, several(v.Replaced)))
	}
	return out
}

// Lines returns one line per failed test, failed spec and flaky test.
func (v Verdict) Lines() (failed, flaky []string) {
	for _, s := range v.Specs {
		if s.Error != "" {
			failed = append(failed, s.Path+": "+firstLine(s.Error))
		}
		for _, t := range s.Tests {
			name := TestName(s.Path, t)
			if t.Result == Fail {
				failed = append(failed, strings.TrimSuffix(name+": "+firstLine(t.Message), ": "))
			}
			if t.Flaky() {
				flaky = append(flaky, name)
			}
		}
	}
	return failed, flaky
}
