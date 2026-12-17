package ci

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/flaky"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/testjson"
	"github.com/versatile-sh/vtc/internal/timing"
)

// Files a shard writes next to its record.
const (
	RecordFile = "record.json"
	StreamFile = "test.json"
	CoverFile  = "cover.out"
	TimesFile  = "times.json"
	LogFile    = "test.log"
	// ResultsFile holds the engine's results of a passed shard that ran with --results.
	ResultsFile = "results.bin"
)

// Result is how a package or a top-level test ended in a shard: pass, fail, skip or, for a package, build-failed.
type Result struct {
	Name   string `json:"name"`
	Result string `json:"result"`
}

// Record is what one shard ran on one machine: the plan and identity it ran under, what the go test -json stream
// says ran, the true verdict, and the flaky labels and opt-in when failures were rerun.
type Record struct {
	Schema    int                  `json:"schema"`
	Plan      string               `json:"plan"`
	Task      string               `json:"task"`
	Shard     int                  `json:"shard"`
	Of        int                  `json:"of"`
	Identity  Identity             `json:"identity"`
	Passed    bool                 `json:"passed"`
	ExitCodes []int                `json:"exit_codes"`
	WallMS    int64                `json:"wall_ms"`
	StreamSHA string               `json:"stream_sha256"`
	Packages  []Result             `json:"packages"`
	Tests     map[string][]Result  `json:"tests"`
	Subtests  map[string][]Subtest `json:"subtests,omitempty"`
	Failed    []string             `json:"failed,omitempty"`
	Cover     bool                 `json:"cover,omitempty"`
	Flaky     *flaky.Report        `json:"flaky,omitempty"`
	FlakyPass bool                 `json:"flaky_pass,omitempty"`
	Died      []string             `json:"died,omitempty"`
	Lanes     []LaneRun            `json:"lanes,omitempty"`
	Reran     map[string]string    `json:"reran,omitempty"`
	Released  []string             `json:"released,omitempty"`
	// Results is the SHA-256 of the file beside the record that holds the shard's passing results, for check --results.
	Results string `json:"results_sha256,omitempty"`
	// Gone names the planned subtests ("package Test/sub") that did not run here and that a run of their whole test did not show either.
	Gone []string `json:"gone,omitempty"`

	StepStreams [][]byte `json:"-"`
}

// LaneRun is what one worker lane of a shard ran, by unit, and how long it took.
type LaneRun struct {
	Units  []string `json:"units"`
	WallMS int64    `json:"wall_ms"`
}

// Ran returns what the record says ran, in the shape the completeness check reads.
func (r Record) Ran() gotest.Ran {
	out := gotest.Ran{Tests: map[string][]string{}}
	for _, p := range r.Packages {
		out.Packages = append(out.Packages, p.Name)
	}
	for pkg, tests := range r.Tests {
		for _, t := range tests {
			out.Tests[pkg] = append(out.Tests[pkg], t.Name)
		}
	}
	return out
}

// FlakyOnly reports whether a flaky report has at least one item and every item is flaky or passes-alone.
func FlakyOnly(rep *flaky.Report) bool {
	if rep == nil || len(rep.Tests) == 0 {
		return false
	}
	for _, it := range rep.Tests {
		if it.Name == "" || (it.Label != flaky.LabelFlaky && it.Label != flaky.LabelPassesAlone) {
			return false
		}
	}
	return true
}

// StreamDigest is the digest of a shard's test.json that its record carries, so a truncated or swapped stream is caught.
func StreamDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ParseRecord reads a record file.
func ParseRecord(data []byte) (Record, error) {
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return Record{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if r.Schema != Schema {
		return Record{}, fmt.Errorf("%w: record schema %d, this vtc reads %d", ErrInvalid, r.Schema, Schema)
	}
	return r, nil
}

// Bytes encodes the record as indented JSON.
func (r Record) Bytes() ([]byte, error) {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

type event struct {
	Action      string
	Package     string
	Test        string
	Output      string
	Elapsed     *float64
	FailedBuild string
	Time        time.Time
}

func eventOf(dec *testjson.Decoder, line []byte) (event, bool) {
	raw, ok := dec.Parse(line)
	if !ok {
		return event{}, false
	}
	at, timed := raw.When()
	elapsed, counted := raw.Seconds()
	return event{Action: raw.Action, Package: raw.Package, Test: raw.Test, Output: raw.Output, Elapsed: elapsed, FailedBuild: raw.FailedBuild, Time: at}, timed && counted
}

// Stream is what one shard's go test -json stream says: package and top-level test results and their times.
type Stream struct {
	Packages []Result
	Tests    map[string][]Result
	Subtests map[string][]Subtest
	Failed   []string
	Died     []string
	times    map[string]time.Duration
	clock    *clocks
	subFail  map[string]bool
	first    map[string]time.Time
	last     map[string]time.Time
	noCut    []string
	shares   map[string]time.Duration
	cached   map[string]bool
}

// Cached returns how many packages the stream shows replayed from the test cache, with a package reported by
// several processes counted once.
func (s Stream) Cached() int { return len(s.cached) }

// ReadStream parses a go test -json stream. Subtests are left out; a build failure is a package result.
// A package reported by several processes is kept once, at its worst result, in the order first seen.
func ReadStream(data []byte) (Stream, error) {
	s := Stream{Tests: map[string][]Result{}, Subtests: map[string][]Subtest{}, times: map[string]time.Duration{}, subFail: map[string]bool{}, first: map[string]time.Time{}, last: map[string]time.Time{}, cached: map[string]bool{}}
	clock := newClocks()
	var subs []string
	running := map[string]map[string]bool{}
	died := map[string]bool{}
	pkgAt := map[string]int{}
	dec := testjson.NewDecoder()
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		e, ok := eventOf(dec, line)
		if !ok {
			continue
		}
		if e.Package != "" && !e.Time.IsZero() {
			if at, seen := s.first[e.Package]; !seen || e.Time.Before(at) {
				s.first[e.Package] = e.Time
			}
			if e.Time.After(s.last[e.Package]) {
				s.last[e.Package] = e.Time
			}
		}
		top := e.Package != "" && e.Test != "" && !strings.Contains(e.Test, "/")
		switch {
		case e.Action == "output" && e.Package != "" && deathLine(e.Output):
			died[e.Package] = true
		case e.Action == "run" && top:
			if running[e.Package] == nil {
				running[e.Package] = map[string]bool{}
			}
			running[e.Package][e.Test] = true
		case top && (e.Action == "pass" || e.Action == "fail" || e.Action == "skip"):
			delete(running[e.Package], e.Test)
		case e.Package != "" && e.Test == "" && e.Action != "output" && len(running[e.Package]) > 0:
			died[e.Package] = true
		}
		if e.Action == "output" && e.Package != "" && e.Test == "" && strings.Contains(e.Output, "\t(cached)") {
			s.cached[e.Package] = true
		}
		clock.observe(e)
		if e.Action != "pass" && e.Action != "fail" && e.Action != "skip" {
			continue
		}
		elapsed := time.Duration(0)
		if e.Elapsed != nil {
			elapsed = time.Duration(*e.Elapsed * float64(time.Second))
		}
		if top, _, nested := strings.Cut(e.Test, "/"); nested && e.Package != "" {
			if e.Action == "fail" {
				s.subFail[e.Package+" "+top] = true
			}
		}
		switch {
		case e.Package == "":
		case e.Test == "":
			res := e.Action
			if e.FailedBuild != "" {
				res = "build-failed"
			}
			s.times[e.Package] += elapsed
			if i, ok := pkgAt[e.Package]; ok {
				prev := s.Packages[i].Result
				if resultRank(res) > resultRank(prev) {
					s.Packages[i].Result = res
					if (prev == "pass" || prev == "skip") && res != "pass" && res != "skip" {
						s.Failed = append(s.Failed, e.Package)
					}
				}
			} else {
				pkgAt[e.Package] = len(s.Packages)
				s.Packages = append(s.Packages, Result{Name: e.Package, Result: res})
				if res != "pass" && res != "skip" {
					s.Failed = append(s.Failed, e.Package)
				}
			}
		case strings.Count(e.Test, "/") == 1:
			key := e.Package + " " + e.Test
			s.Subtests[e.Package] = append(s.Subtests[e.Package], Subtest{Name: e.Test, Result: e.Action,
				ElapsedMS: elapsed.Milliseconds(), ActiveMS: clock.active(key, elapsed).Milliseconds()})
			s.times[key] += elapsed
			if !slices.Contains(subs, key) {
				subs = append(subs, key)
			}
		case !strings.Contains(e.Test, "/"):
			s.Tests[e.Package] = append(s.Tests[e.Package], Result{Name: e.Test, Result: e.Action})
			s.times[e.Package+" "+e.Test] += elapsed
			if e.Action == "fail" {
				s.Failed = append(s.Failed, e.Package+"."+e.Test)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return Stream{}, fmt.Errorf("read test stream: %w", err)
	}
	s.Died = slices.Sorted(maps.Keys(died))
	s.learnSubtests(clock, subs)
	s.clock = clock
	s.shares = clock.topShares(s.times)
	return s, nil
}

func deathLine(out string) bool {
	for _, prefix := range []string{"panic: ", "fatal error: ", "signal: ", "SIGQUIT: "} {
		if strings.HasPrefix(out, prefix) {
			return true
		}
	}
	return false
}

func resultRank(res string) int {
	switch res {
	case "skip":
		return 0
	case "pass":
		return 1
	case "fail":
		return 2
	case "build-failed":
		return 3
	default:
		return 0
	}
}

// Timing returns the timing run of the units of shard i: a whole package by its package time, a test of a cut
// package by its test time, and every top-level test of a whole package when the plan may cut by test.
func (s Stream) Timing(p Plan, i int, at time.Time, tests bool) timing.Run {
	pass := map[string]bool{}
	for _, r := range s.Packages {
		pass[r.Name] = r.Result == "pass" || r.Result == "skip"
	}
	for pkg, rs := range s.Tests {
		for _, r := range rs {
			pass[pkg+" "+r.Name] = r.Result != "fail"
		}
	}
	run := timing.Run{At: at}
	add := func(u string) {
		d, ok := s.times[u]
		if !ok {
			return
		}
		if share, shared := s.shares[u]; shared {
			d = share
		}
		run.Units = append(run.Units, timing.Result{Unit: u, Milliseconds: d.Milliseconds(), Pass: pass[u]})
	}
	for pkg, rs := range s.Subtests {
		for _, r := range rs {
			pass[pkg+" "+r.Name] = r.Result != "fail"
		}
	}
	var extra []string
	var handled map[string]bool
	if tests {
		var passed map[string]bool
		extra, handled, passed = s.learnDescended(p, i)
		maps.Copy(pass, passed)
	}
	for _, u := range p.Shards[i].Units {
		add(u)
		if pkg, _, isTest := strings.Cut(u, " "); !isTest && tests {
			for _, t := range slices.Sorted(maps.Keys(testNames(s.Tests[pkg]))) {
				add(pkg + " " + t)
			}
		}
	}
	if tests {
		for _, u := range extra {
			add(u)
		}
		s.heavySubtests(p, i, handled, add)
	}
	return run
}

// ParentOnlyFailures returns the units "<package> <Test>" of the tests p cut by subtest whose own fail event is the only
// failure of the package: no failing subtest under it, no other failing test, no death, no build failure.
func (s Stream) ParentOnlyFailures(p Plan) []string {
	var out []string
	for pkg, rs := range s.Tests {
		if slices.Contains(s.Died, pkg) || s.packageResult(pkg) != "fail" {
			continue
		}
		var found []string
		clean := true
		for _, r := range rs {
			key := pkg + " " + r.Name
			switch {
			case r.Result != "fail":
			case len(p.Subtests[pkg][r.Name]) > 0 && !s.subFail[key]:
				found = append(found, key)
			default:
				clean = false
			}
		}
		if clean {
			out = append(out, found...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (s Stream) packageResult(pkg string) string {
	for _, r := range s.Packages {
		if r.Name == pkg {
			return r.Result
		}
	}
	return ""
}

// WholePassed reports whether s, the stream of a whole run of test in pkg, is clean: the package passed, did not die,
// and neither it nor any test in it failed.
func (s Stream) WholePassed(pkg, test string) bool {
	if s.packageResult(pkg) != "pass" || slices.Contains(s.Died, pkg) || len(s.Failed) != 0 {
		return false
	}
	ran := false
	for _, r := range s.Tests[pkg] {
		if r.Name == test {
			ran = true
		}
		if r.Result == "fail" {
			return false
		}
	}
	return ran
}

// Resolve takes passed, the units ParentOnlyFailures returned whose whole run passed: ShardTimes records them as no-cut
// tests, and the parent's failure becomes a pass, and the package's when nothing else failed in it.
func (s *Stream) Resolve(passed []string) {
	s.noCut = slices.DeleteFunc(s.noCut, func(u string) bool { return strings.Contains(u, " ") })
	for _, u := range passed {
		pkg, test, _ := strings.Cut(u, " ")
		failing := slices.ContainsFunc(s.Tests[pkg], func(r Result) bool { return r.Name == test && r.Result == "fail" })
		if !failing || slices.Contains(s.Died, pkg) || s.packageResult(pkg) != "fail" {
			continue
		}
		s.noCut = append(s.noCut, u)
		for i := range s.Tests[pkg] {
			if s.Tests[pkg][i].Name == test {
				s.Tests[pkg][i].Result = "pass"
			}
		}
		s.Failed = slices.DeleteFunc(s.Failed, func(f string) bool { return f == pkg+"."+test })
		if slices.ContainsFunc(s.Tests[pkg], func(r Result) bool { return r.Result == "fail" }) {
			continue
		}
		for i := range s.Packages {
			if s.Packages[i].Name == pkg {
				s.Packages[i].Result = "pass"
			}
		}
		s.Failed = slices.DeleteFunc(s.Failed, func(f string) bool { return f == pkg })
	}
}

// ReleasedUnits returns the units Resolve released, sorted.
func (s Stream) ReleasedUnits() []string {
	return slices.Sorted(slices.Values(s.noCut))
}

// Released returns data, the go test -json stream this Stream read, with the fail events of the tests Resolve released,
// and of the packages it cleared, turned into passes, for the reports; the stream itself stays as it ran.
func (s Stream) Released(data []byte) []byte {
	if len(s.noCut) == 0 {
		return data
	}
	released := map[string]bool{}
	cleared := map[string]bool{}
	for _, u := range s.noCut {
		pkg, _, isTest := strings.Cut(u, " ")
		if !isTest {
			continue
		}
		released[u] = true
		cleared[pkg] = s.packageResult(pkg) == "pass"
	}
	var out bytes.Buffer
	for line := range bytes.Lines(data) {
		out.Write(s.release(line, released, cleared))
	}
	return out.Bytes()
}

func (s Stream) release(line []byte, released, cleared map[string]bool) []byte {
	if !bytes.Contains(line, []byte(`"Action":"fail"`)) {
		return line
	}
	var fields map[string]json.RawMessage
	var e event
	if json.Unmarshal(line, &fields) != nil || json.Unmarshal(line, &e) != nil || e.Action != "fail" {
		return line
	}
	if (e.Test == "" && cleared[e.Package] && e.FailedBuild == "") || (e.Test != "" && released[e.Package+" "+e.Test]) {
		fields["Action"] = json.RawMessage(`"pass"`)
		if data, err := json.Marshal(fields); err == nil {
			return append(data, '\n')
		}
	}
	return line
}

func testNames(rs []Result) map[string]bool {
	out := map[string]bool{}
	for _, r := range rs {
		out[r.Name] = true
	}
	return out
}

// ShardTimes is the timing file of shard i: its unit times, every unit of the plan seen, and one overhead sample:
// per package from the lanes or the shard wall, or for a single-process plan the startup. on is the machine, zero if unknown.
func (s Stream) ShardTimes(p Plan, i int, at time.Time, tests bool, wall time.Duration, lanes []LaneRun, on Host) (timing.File, error) {
	f := timing.File{Schema: timing.Schema, Step: p.Task, Splitter: Splitter, Plans: p.Generation}
	run := s.Timing(p, i, at, tests)
	run.Gen = p.Generation
	if err := f.Record(run); err != nil {
		return timing.File{}, err
	}
	var seen []string
	for _, u := range p.units() {
		if _, _, sub, isSub := splitUnit(u); !isSub || sub == "" {
			seen = append(seen, u)
		}
	}
	for _, r := range run.Units {
		seen = append(seen, r.Unit)
	}
	seen = append(seen, p.Cut...)
	for _, u := range seen {
		unit := f.Units[u]
		unit.Seen = p.Generation
		f.Units[u] = unit
	}
	for _, u := range s.noCut {
		unit := f.Units[u]
		unit.Seen, unit.NoCut = p.Generation, true
		f.Units[u] = unit
	}
	if m, ok := s.machine(p.Shards[i].Units, at, on); ok {
		m.Gen = p.Generation
		f.Machines = []timing.Machine{m}
	}
	if p.Single {
		if d, ok := s.startup(p.Shards[i].Units, wall, lanes); ok {
			f.Startup = []timing.Sample{{Milliseconds: d.Milliseconds(), At: at.UTC(), Pass: true, Gen: p.Generation}}
		}
		return f, nil
	}
	if on.SideBySide > 0 {
		if per, ok := s.besideOverhead(p.Shards[i].Units, wall, on); ok {
			f.Overhead = []timing.Sample{{Milliseconds: per.Milliseconds(), At: at.UTC(), Pass: true, Gen: p.Generation}}
		}
		return f, nil
	}
	var over time.Duration
	var n int
	if len(lanes) == 0 {
		over, n = s.laneOverhead(p.Shards[i].Units, wall)
	} else {
		for _, lane := range lanes {
			left, pkgs := s.laneOverhead(lane.Units, time.Duration(lane.WallMS)*time.Millisecond)
			over += left
			n += pkgs
		}
	}
	if n > 0 {
		per := over / time.Duration(n)
		f.Overhead = []timing.Sample{{Milliseconds: per.Milliseconds(), At: at.UTC(), Pass: true, Gen: p.Generation}}
	}
	return f, nil
}

func (s Stream) startup(units []string, wall time.Duration, lanes []LaneRun) (time.Duration, bool) {
	if len(lanes) == 0 {
		lanes = []LaneRun{{Units: units, WallMS: wall.Milliseconds()}}
	}
	var out time.Duration
	var found bool
	for _, lane := range lanes {
		var first, last time.Time
		for _, u := range lane.Units {
			pkg, _, _ := strings.Cut(u, " ")
			if at, ok := s.first[pkg]; ok && (first.IsZero() || at.Before(first)) {
				first = at
			}
			if at := s.last[pkg]; at.After(last) {
				last = at
			}
		}
		if first.IsZero() || last.IsZero() {
			continue
		}
		found = true
		out = max(out, time.Duration(lane.WallMS)*time.Millisecond-last.Sub(first))
	}
	return max(out, 0), found
}

// Host is the machine of a shard that ran its commands side by side: its cores, the packages go test ran at once and the
// CPU the commands used.
type Host struct {
	Cores      int
	SideBySide int
	CPU        time.Duration
}

func (s Stream) chains(units []string) (pkgs int, longest, sum time.Duration) {
	by := map[string]time.Duration{}
	for _, u := range units {
		pkg, _, _ := strings.Cut(u, " ")
		if s.cached[pkg] {
			continue
		}
		d := s.times[u]
		if share, ok := s.shares[u]; ok {
			d = share
		}
		by[pkg] += d
		sum += d
	}
	for _, d := range by {
		longest = max(longest, d)
	}
	return len(by), longest, sum
}

func (s Stream) machine(units []string, at time.Time, on Host) (timing.Machine, bool) {
	_, _, sum := s.chains(units)
	if on.SideBySide < 1 || on.Cores < 1 || sum < time.Millisecond {
		return timing.Machine{}, false
	}
	return timing.Machine{Cores: on.Cores, SideBySide: on.SideBySide, TestsMS: sum.Milliseconds(), CPUMS: on.CPU.Milliseconds(), At: at.UTC()}, true
}

func (s Stream) besideOverhead(units []string, wall time.Duration, on Host) (time.Duration, bool) {
	pkgs, longest, sum := s.chains(units)
	if pkgs == 0 {
		return 0, false
	}
	places := timing.PlacesOf(on.SideBySide, on.Cores, sum, on.CPU)
	tests := max(longest, time.Duration(float64(sum)/places))
	return max(wall-tests, 0) / time.Duration(pkgs), true
}

func (s Stream) laneOverhead(units []string, wall time.Duration) (time.Duration, int) {
	var spent time.Duration
	pkgs := map[string]bool{}
	for _, u := range units {
		spent += s.times[u]
		pkg, _, _ := strings.Cut(u, " ")
		pkgs[pkg] = true
	}
	return max(wall-spent, 0), len(pkgs)
}

func (s Stream) heavySubtests(p Plan, shard int, handled map[string]bool, add func(string)) {
	held := p.splitParents(shard)
	for pkg, rs := range s.Subtests {
		heavy := map[string]bool{}
		for _, r := range rs {
			test, sub, _ := strings.Cut(r.Name, "/")
			switch frozen := p.Subtests[pkg][test]; {
			case handled[pkg+" "+test]:
			case len(frozen) == 0:
				if s.times[pkg+" "+test] >= SubtestFloor {
					heavy[test] = true
				}
			case slices.Contains(held[pkg][test], "") && !slices.Contains(frozen, sub):
				add(pkg + " " + r.Name)
			}
		}
		for _, test := range slices.Sorted(maps.Keys(heavy)) {
			add(pkg + " " + test + remainderSep)
		}
		for _, r := range rs {
			if test, _, _ := strings.Cut(r.Name, "/"); heavy[test] && !handled[pkg+" "+test] {
				add(pkg + " " + r.Name)
			}
		}
	}
}

// PlannedSubtests returns the planned units of the tests plan p cuts by subtest: first-level subtests, or the deeper frozen units and the leaves outside them.
func (s Stream) PlannedSubtests(p Plan) map[string][]Subtest {
	var out map[string][]Subtest
	for pkg, rs := range s.Subtests {
		for _, r := range rs {
			if test, _, _ := strings.Cut(r.Name, "/"); len(p.Subtests[pkg][test]) > 0 && !hasDeep(p.Subtests[pkg][test]) {
				if out == nil {
					out = map[string][]Subtest{}
				}
				out[pkg] = append(out[pkg], r)
			}
		}
	}
	for pkg, rs := range s.deepSubtests(p) {
		if out == nil {
			out = map[string][]Subtest{}
		}
		out[pkg] = append(out[pkg], rs...)
	}
	return out
}

func (s Stream) learnSubtests(clock *clocks, subs []string) {
	sums := map[string]time.Duration{}
	for _, key := range subs {
		pkg, name, _ := strings.Cut(key, " ")
		top, _, _ := strings.Cut(name, "/")
		sums[pkg+" "+top] += clock.active(key, s.times[key])
	}
	for _, key := range subs {
		pkg, name, _ := strings.Cut(key, " ")
		top, _, _ := strings.Cut(name, "/")
		topKey := pkg + " " + top
		s.times[key] = time.Duration(float64(clock.active(key, s.times[key])) * clock.share(topKey, sums[topKey]))
	}
	for top, sum := range sums {
		s.times[top] = max(s.times[top], clock.wall(top))
		s.times[top+remainderSep] = clock.setup(top, s.times[top], sum)
	}
}
