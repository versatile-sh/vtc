// Package ci freezes a go test listing into a plan of n shards for n machines, describes what one shard runs,
// reads what it ran and checks that the records of all shards cover the plan exactly once.
package ci

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/partition"
	"github.com/versatile-sh/vtc/internal/timing"
)

// Schema is the version of the plan and record files this package writes.
const Schema = 1

// Splitter is the timing identity of every plan: the gotest splitter.
const Splitter = "gotest"

const minCutGain = 0.10

const minCutPayback = 0.35

func beats(try, best layout) bool {
	if len(try.cut) > len(best.cut) {
		if try.predicted == best.predicted {
			return restBeats(try, best)
		}
		saved := best.predicted - try.predicted
		paid := try.extra - best.extra
		return float64(try.predicted) < float64(best.predicted)*(1-minCutGain) && float64(saved) >= float64(paid)*minCutPayback
	}
	if try.predicted != best.predicted {
		return try.predicted < best.predicted
	}
	return slices.Compare(try.costs, best.costs) < 0
}

func restBeats(try, best layout) bool {
	for i := 1; i < min(len(try.costs), len(best.costs)); i++ {
		if try.costs[i] == best.costs[i] {
			continue
		}
		saved := best.costs[i] - try.costs[i]
		paid := try.extra - best.extra
		return float64(try.costs[i]) < float64(best.costs[i])*(1-minCutGain) && float64(saved) >= float64(paid)*minCutPayback
	}
	return false
}

// ErrInvalid reports a plan or a record that cannot be used.
var ErrInvalid = errors.New("invalid plan or record")

// Identity is what must be equal between the machine that planned and every machine that runs a shard. Build holds the
// go env values that change what compiles (CGO_ENABLED, GOEXPERIMENT, the GOARCH level); Tool is this binary's version.
type Identity struct {
	Commit    string `json:"commit,omitempty"`
	Tree      string `json:"tree"`
	Flags     string `json:"flags"`
	GOFLAGS   string `json:"goflags"`
	Toolchain string `json:"toolchain"`
	Build     string `json:"build"`
	Tool      string `json:"tool"`
	Runner    string `json:"runner,omitempty"`
	Timeout   string `json:"timeout,omitempty"`
	Routing   string `json:"routing,omitempty"`

	// Base is the tree hash with every untracked file the plan saw left out; a shard compares it after leaving out its own report paths.
	Base string `json:"base,omitempty"`
	// Untracked maps each untracked, non-ignored file the plan saw (project-relative, slash-separated) to the SHA-256 of its content.
	Untracked map[string]string `json:"untracked,omitempty"`
}

// Diff names every field of id that differs from want, as "field: want → got".
func (id Identity) Diff(want Identity) []string {
	var out []string
	add := func(name, w, g string) {
		if w != g {
			out = append(out, fmt.Sprintf("%s: %q in the plan, %q here", name, w, g))
		}
	}
	add("commit", want.Commit, id.Commit)
	add("tree", want.Tree, id.Tree)
	add("flags", want.Flags, id.Flags)
	add("GOFLAGS", want.GOFLAGS, id.GOFLAGS)
	add("toolchain", want.Toolchain, id.Toolchain)
	add("build", want.Build, id.Build)
	add("tool", want.Tool, id.Tool)
	add("runner", want.Runner, id.Runner)
	add("timeout", want.Timeout, id.Timeout)
	add("routing", want.Routing, id.Routing)
	return out
}

// Listing is the frozen package list of a plan and the top-level tests of every package.
type Listing struct {
	Packages []string            `json:"packages"`
	Tests    map[string][]string `json:"tests,omitempty"`
}

// Module is a directory under the step's directory in which a plan lists and runs packages, and the packages it listed there.
type Module struct {
	Dir      string   `json:"dir"`
	Packages []string `json:"packages"`
}

// Shard is one machine's part of a plan: its index from 0, the units it runs and their estimated total.
type Shard struct {
	Index      int      `json:"index"`
	Units      []string `json:"units"`
	EstimateMS int64    `json:"estimate_ms"`
}

// Plan is the frozen listing of a task, its identity, and the units of each shard. A unit is an import path, "path Test"
// for a top-level test of a package cut by test, or "path Test/sub" and "path Test/" for a test cut by subtest.
type Plan struct {
	Schema      int                            `json:"schema"`
	Gate        string                         `json:"gate"`
	Task        string                         `json:"task"`
	Dir         string                         `json:"dir,omitempty"`
	Patterns    []string                       `json:"patterns"`
	Identity    Identity                       `json:"identity"`
	Generation  int                            `json:"generation"`
	Listing     Listing                        `json:"listing"`
	Modules     []Module                       `json:"modules,omitempty"`
	TestMain    []string                       `json:"testmain,omitempty"`
	WholeTests  bool                           `json:"whole_tests"`
	Cut         []string                       `json:"cut,omitempty"`
	Subtests    map[string]map[string][]string `json:"subtests,omitempty"`
	Digest      string                         `json:"listing_digest"`
	Method      string                         `json:"method"`
	Even        bool                           `json:"even,omitempty"`
	Unknown     []string                       `json:"unknown,omitempty"`
	OverheadMS  int64                          `json:"overhead_ms"`
	StartupMS   int64                          `json:"startup_ms,omitempty"`
	Places      float64                        `json:"places,omitempty"`
	Single      bool                           `json:"single_process,omitempty"`
	EstimatesMS map[string]int64               `json:"estimates_ms,omitempty"`
	// TestEstimatesMS is the estimated milliseconds of each top-level test of a package the plan left whole.
	TestEstimatesMS map[string]map[string]int64 `json:"test_estimates_ms,omitempty"`
	PredictedMS     int64                       `json:"predicted_ms"`
	IdealMS         int64                       `json:"ideal_ms"`
	Selection       *Selection                  `json:"selection,omitempty"`
	// Narrowed says which change left packages out of the listing, and is empty for a plan of every package its patterns match.
	Narrowed string `json:"narrowed,omitempty"`
	// IgnoredTests are the tests of each _test.go file in a folder git ignores, which the tree hash does not cover.
	IgnoredTests map[string][]string `json:"ignored_tests,omitempty"`
	// Run names the planning run, so that no record left by an earlier plan of the same content stands for a shard of this one.
	Run    string  `json:"run,omitempty"`
	Shards []Shard `json:"shards"`
}

// NoPackages reports whether the patterns of p matched no package and nothing narrowed them: go test fails there, with no packages to test.
func (p Plan) NoPackages() bool {
	return len(p.Listing.Packages) == 0 && p.Narrowed == "" && (p.Selection == nil || p.Selection.Listed == 0)
}

// NothingAffected reports whether a change narrowed p to no package, so that no test runs and none has to.
func (p Plan) NothingAffected() bool {
	return len(p.Listing.Packages) == 0 && p.Narrowed != ""
}

// NoPackagesMessage names the patterns of a plan for which NoPackages holds, and what go test does with them.
func (p Plan) NoPackagesMessage() string {
	return fmt.Sprintf("%s matched no packages: no packages to test, and go test fails too (fix: name a pattern that holds packages, or remove the task)", strings.Join(p.Patterns, " "))
}

// Input is what Build plans from: the task, its packages, what each one's test files declare, the timings, the shard count,
// the pinned and the locally learned overhead (zero when none), and whether a shard runs its commands side by side.
type Input struct {
	Gate     string
	Task     string
	Dir      string
	Patterns []string
	Identity Identity
	Packages []string
	Declared map[string]Declared
	Modules  []Module
	CutTests bool
	Subtests bool
	NoCut    []string
	Times    timing.File
	Shards   int
	Overhead time.Duration
	Local    time.Duration
	Single   bool
	Beside   bool

	Selection *Selection
	Narrowed  string
	Run       string
	Ignored   map[string][]string
	ForceCut  []string
}

// Build assigns the units of in to in.Shards shards, minimizing the slowest one with each package's overhead counted
// once per shard it runs in. A package is cut by test only when that gains minCutGain and repays over a third of the builds it adds.
func Build(in Input) (Plan, error) {
	if in.Shards < 1 {
		return Plan{}, fmt.Errorf("%w: the shard count must be at least 1", ErrInvalid)
	}
	if in.Task == "" {
		return Plan{}, fmt.Errorf("%w: no task", ErrInvalid)
	}
	for _, pat := range in.NoCut {
		if _, err := path.Match(pat, ""); err != nil {
			return Plan{}, fmt.Errorf("%w: nocut pattern %q: %w", ErrInvalid, pat, err)
		}
	}
	pkgs := slices.Compact(slices.Sorted(slices.Values(in.Packages)))
	listing := Listing{Packages: pkgs, Tests: map[string][]string{}}
	var testMain []string
	for _, p := range pkgs {
		d := in.Declared[p]
		if len(d.Tests) > 0 {
			listing.Tests[p] = slices.Compact(slices.Sorted(slices.Values(d.Tests)))
		}
		if d.TestMain {
			testMain = append(testMain, p)
		}
	}
	est := newEstimator(in.Times, listing.Tests, pkgs)
	overhead := overheadOf(in)
	var startup time.Duration
	if in.Single {
		startup, _ = in.Times.StartupCost()
	}
	l := layouter{in: in, pkgs: pkgs, tests: listing.Tests, est: est, overhead: overhead, even: est.none(), machine: machine{overhead: overhead}}
	if places, ok := in.Times.Places(); ok && in.Beside && !l.even {
		l.machine.places = places
	}
	if in.Subtests && in.CutTests && in.Shards > 1 && !l.even {
		l.subs = l.freeze()
	}
	whole, err := l.layout(nil, false)
	if err != nil {
		return Plan{}, err
	}
	best := whole
	if !l.even && in.CutTests && in.Shards > 1 {
		names := l.candidates()
		for pass, again := 0, true; again && pass <= len(names); pass++ {
			again = false
			for i, c := range names {
				cut := append(slices.Clone(best.cut), c)
				if l.machine.known() {
					if i >= maxCutTries {
						break
					}
					cut = names[:i+1]
				} else if slices.Contains(best.cut, c) {
					continue
				}
				try, err := l.layout(slices.Clone(cut), false)
				if err != nil {
					return Plan{}, err
				}
				if beats(try, best) {
					best, again = try, !l.machine.known()
				}
			}
		}
	}
	if best, err = l.final(whole, best); err != nil {
		return Plan{}, err
	}
	p := Plan{Schema: Schema, Gate: in.Gate, Task: in.Task, Dir: in.Dir, Patterns: slices.Clone(in.Patterns), Identity: in.Identity,
		Generation: generation(in), Listing: listing, Modules: in.Modules, TestMain: testMain, WholeTests: wholeTests(in.Identity.Flags), Cut: best.cut,
		Subtests: l.subtestsOf(best.cut), Method: best.method, Even: l.even, Selection: in.Selection, Narrowed: in.Narrowed, Run: in.Run, IgnoredTests: in.Ignored}
	p.Digest = digest(p)
	for i, b := range best.bins {
		p.Shards = append(p.Shards, Shard{Index: i, Units: b})
	}
	if l.even {
		return p, nil
	}
	p.Unknown = best.unknown
	p.OverheadMS = overhead.Milliseconds()
	p.StartupMS, p.Single, p.Places = startup.Milliseconds(), in.Single, l.machine.places
	p.EstimatesMS = map[string]int64{}
	var total, largest time.Duration
	for _, u := range best.units {
		w := best.weights[u]
		p.EstimatesMS[u] = w.Milliseconds()
		total += w
		if !strings.Contains(u, " ") {
			w += overhead
		}
		largest = max(largest, w)
	}
	ideal := (total + overhead*time.Duration(len(pkgs))) / time.Duration(in.Shards)
	if l.machine.known() {
		ideal = l.evenShare(total, len(pkgs))
	}
	p.IdealMS = (max(ideal, largest) + startup).Milliseconds()
	for i := range p.Shards {
		p.Shards[i].EstimateMS = l.machine.cost(p.Shards[i].Units, best.weights).Milliseconds()
		if len(p.Shards[i].Units) > 0 {
			p.Shards[i].EstimateMS += startup.Milliseconds()
		}
		p.PredictedMS = max(p.PredictedMS, p.Shards[i].EstimateMS)
	}
	p.TestEstimatesMS = l.testEstimates(best.cut, p.WholeTests)
	return p, nil
}

func generation(in Input) int {
	narrowed := in.Narrowed != "" || in.Selection != nil && !in.Selection.All
	if narrowed && in.Times.Plans > 0 {
		return in.Times.Plans
	}
	return in.Times.Plans + 1
}

func overheadOf(in Input) time.Duration {
	if in.Overhead > 0 {
		return in.Overhead
	}
	if in.Single {
		return 0
	}
	if d, ok := in.Times.PackageOverhead(); ok {
		return d
	}
	if in.Local > 0 {
		return in.Local
	}
	return gotest.DefaultOverhead
}

func wholeTests(flags string) bool {
	for _, f := range strings.Fields(flags) {
		name, _, _ := strings.Cut(strings.TrimLeft(f, "-"), "=")
		switch strings.TrimPrefix(name, "test.") {
		case "run", "skip", "list":
			return false
		}
	}
	return true
}

func shardCost(units []string, weights map[string]time.Duration, overhead time.Duration) time.Duration {
	var sum time.Duration
	for _, u := range units {
		sum += weights[u]
	}
	return sum + overhead*time.Duration(len(packagesOf(units)))
}

func packagesOf(units []string) map[string]bool {
	pkgs := map[string]bool{}
	for _, u := range units {
		pkg, _, _ := strings.Cut(u, " ")
		pkgs[pkg] = true
	}
	return pkgs
}

type layouter struct {
	subs     map[string]map[string][]string
	in       Input
	pkgs     []string
	tests    map[string][]string
	est      *estimator
	overhead time.Duration
	even     bool
	machine  machine
}

func (l layouter) evenShare(tests time.Duration, pkgs int) time.Duration {
	k := time.Duration(l.in.Shards)
	return l.overhead*time.Duration(pkgs)/k + time.Duration(float64(tests/k)/l.machine.places)
}

type layout struct {
	cut       []string
	units     []string
	weights   map[string]time.Duration
	unknown   []string
	bins      [][]string
	method    string
	predicted time.Duration
	extra     time.Duration
	costs     []time.Duration
}

func (l layouter) final(whole, cut layout) (layout, error) {
	tries := []layout{whole}
	for _, c := range [][]string{nil, cut.cut} {
		exact, err := l.layout(slices.Clone(c), true)
		if err != nil {
			return layout{}, err
		}
		tries = append(tries, exact)
		if len(cut.cut) == 0 {
			break
		}
	}
	if len(cut.cut) > 0 {
		tries = append(tries, cut)
	}
	best := tries[0]
	for _, t := range tries[1:] {
		if beats(t, best) {
			best = t
		}
	}
	return best, nil
}

func (l layouter) testEstimates(cut []string, whole bool) map[string]map[string]int64 {
	if l.even || !whole || !l.in.CutTests {
		return nil
	}
	out := map[string]map[string]int64{}
	for _, pkg := range l.pkgs {
		if slices.Contains(cut, pkg) {
			continue
		}
		tests := l.tests[pkg]
		if len(tests) < 2 || len(gotest.RunPattern(tests)) > gotest.PatternBudget {
			continue
		}
		if _, timed := l.est.estimate(pkg); !timed {
			continue
		}
		m := make(map[string]int64, len(tests))
		for _, test := range tests {
			d, _ := l.est.estimate(pkg + " " + test)
			m[test] = d.Milliseconds()
		}
		out[pkg] = m
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (l layouter) candidates() []string {
	type cand struct {
		pkg string
		w   time.Duration
	}
	var total, sum time.Duration
	var all []cand
	for _, p := range l.pkgs {
		d, timed := l.est.estimate(p)
		total += d + l.overhead
		sum += d
		tests := l.tests[p]
		if slices.Contains(l.in.ForceCut, p) || l.keepWhole(p) || !timed || (len(tests) < 2 && len(l.subs[p]) == 0) || len(gotest.RunPattern(tests)) > gotest.PatternBudget {
			continue
		}
		all = append(all, cand{p, d + l.overhead})
	}
	target := total / time.Duration(l.in.Shards)
	if l.machine.known() {
		target = l.evenShare(sum, len(l.pkgs))
	}
	slices.SortFunc(all, func(a, b cand) int {
		if a.w != b.w {
			return cmp.Compare(b.w, a.w)
		}
		return strings.Compare(a.pkg, b.pkg)
	})
	var out []string
	for _, c := range all {
		if c.w > target {
			out = append(out, c.pkg)
		}
	}
	return out
}

func (l layouter) layout(cut []string, exact bool) (layout, error) {
	cut = slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(cut), l.in.ForceCut...))))
	out := layout{cut: cut, weights: map[string]time.Duration{}}
	var items []partition.Item
	for _, p := range l.pkgs {
		if !slices.Contains(cut, p) {
			out.units = append(out.units, p)
			continue
		}
		for _, t := range l.tests[p] {
			out.units = append(out.units, testUnits(p, t, l.subs[p][t])...)
		}
	}
	pieces := map[string]int{}
	for _, u := range out.units {
		pkg, _, _ := strings.Cut(u, " ")
		pieces[pkg]++
	}
	for _, u := range out.units {
		d, timed := l.est.estimate(u)
		if l.even {
			pkg, _, _ := strings.Cut(u, " ")
			d = time.Duration(max(l.in.Declared[pkg].Bytes, 1)) * time.Microsecond
		} else if !timed {
			out.unknown = append(out.unknown, u)
		}
		out.weights[u] = d
		w := d
		pkg, _, isTest := strings.Cut(u, " ")
		switch {
		case l.even:
		case isTest:
			n := pieces[pkg]
			w = max(d+(l.overhead+l.setup(u))*time.Duration(min(n, l.in.Shards))/time.Duration(n), time.Millisecond)
		default:
			w = d + l.overhead
		}
		if !l.even && w < time.Millisecond {
			w = time.Millisecond
		}
		items = append(items, partition.Item{ID: u, Weight: w})
	}
	var bins [][]string
	method := "side-by-side"
	if l.machine.known() {
		bins = l.machine.pack(out.units, l.withSetup(out, pieces), l.in.Shards)
	} else {
		var err error
		if bins, method, err = pack(items, l.in.Shards, exact); err != nil {
			return layout{}, fmt.Errorf("partition %d units into %d shards: %w", len(items), l.in.Shards, err)
		}
	}
	if len(cut) > 0 && !l.even {
		if !l.machine.known() {
			consolidate(bins, out.weights, l.overhead)
		}
		if whole := slices.DeleteFunc(alone(bins, cut), func(p string) bool { return slices.Contains(l.in.ForceCut, p) }); len(whole) > 0 {
			return l.layout(slices.DeleteFunc(slices.Clone(cut), func(p string) bool { return slices.Contains(whole, p) }), exact)
		}
	}
	out.bins, out.method = bins, method
	runs := 0
	for _, b := range bins {
		c := l.machine.cost(b, out.weights)
		out.predicted = max(out.predicted, c)
		out.costs = append(out.costs, c)
		runs += len(packagesOf(b))
	}
	slices.SortFunc(out.costs, func(a, b time.Duration) int { return cmp.Compare(b, a) })
	out.extra = l.overhead * time.Duration(max(runs-len(l.pkgs), 0))
	return out, nil
}

func (l layouter) withSetup(lay layout, pieces map[string]int) map[string]time.Duration {
	out := maps.Clone(lay.weights)
	for u, d := range lay.weights {
		if pkg, _, isTest := strings.Cut(u, " "); isTest {
			n := pieces[pkg]
			out[u] = d + l.setup(u)*time.Duration(min(n, l.in.Shards))/time.Duration(n)
		}
	}
	return out
}

type estimator struct {
	times  timing.File
	tests  map[string][]string
	pred   map[string]timedEstimate
	sib    map[string]siblings
	pkgMid time.Duration
	tstMid time.Duration
	allMid time.Duration
	hasPkg bool
	hasTst bool
}

type timedEstimate struct {
	d  time.Duration
	ok bool
}

type siblings struct {
	mid     time.Duration
	timed   bool
	untimed int
}

func newEstimator(times timing.File, tests map[string][]string, pkgs []string) *estimator {
	e := &estimator{times: times, tests: tests, pred: map[string]timedEstimate{}, sib: map[string]siblings{}}
	var pk, ts []time.Duration
	for _, p := range pkgs {
		if d, ok := e.predict(p); ok {
			pk = append(pk, d)
		}
		var mine []time.Duration
		untimed := 0
		for _, t := range tests[p] {
			if d, ok := e.predict(p + " " + t); ok {
				mine = append(mine, d)
				continue
			}
			untimed++
		}
		ts = append(ts, mine...)
		e.sib[p] = siblings{mid: median(mine), timed: len(mine) > 0, untimed: untimed}
	}
	e.hasPkg, e.hasTst = len(pk) > 0, len(ts) > 0
	e.pkgMid, e.tstMid, e.allMid = median(pk), median(ts), median(append(slices.Clone(pk), ts...))
	return e
}

func (e *estimator) predict(u string) (time.Duration, bool) {
	if c, ok := e.pred[u]; ok {
		return c.d, c.ok
	}
	d, ok := e.times.Predict(u)
	e.pred[u] = timedEstimate{d, ok}
	return d, ok
}

func (e *estimator) none() bool { return !e.hasPkg && !e.hasTst }

func (e *estimator) estimate(u string) (time.Duration, bool) {
	pkg, _, isTest := strings.Cut(u, " ")
	if d, ok := e.predict(u); ok {
		if !isTest {
			d += e.untimed(pkg)
		}
		return d, true
	}
	if isTest {
		if _, test, _ := strings.Cut(u, " "); strings.Contains(test, "/") {
			return 0, true
		}
		return e.test(pkg), false
	}
	s := e.sib[pkg]
	if s.timed {
		var sum time.Duration
		for _, t := range e.tests[pkg] {
			if d, ok := e.predict(pkg + " " + t); ok {
				sum += d
			}
		}
		return sum + time.Duration(s.untimed)*s.mid, true
	}
	if e.hasPkg {
		return e.pkgMid, false
	}
	return e.allMid, false
}

func (e *estimator) untimed(pkg string) time.Duration {
	s := e.sib[pkg]
	if !s.timed {
		return 0
	}
	return time.Duration(s.untimed) * s.mid
}

func (e *estimator) test(pkg string) time.Duration {
	if s := e.sib[pkg]; s.timed {
		return s.mid
	}
	if e.hasTst {
		return e.tstMid
	}
	return e.allMid
}

func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(ds))
	return s[(len(s)-1)/2]
}

func digest(p Plan) string {
	h := sha256.New()
	for _, pkg := range p.Listing.Packages {
		fmt.Fprintf(h, "p %s\n", pkg)
	}
	for _, pkg := range slices.Sorted(maps.Keys(p.Listing.Tests)) {
		for _, t := range p.Listing.Tests[pkg] {
			fmt.Fprintf(h, "t %s %s\n", pkg, t)
		}
	}
	for _, pkg := range p.Cut {
		fmt.Fprintf(h, "c %s\n", pkg)
	}
	for _, pkg := range slices.Sorted(maps.Keys(p.Subtests)) {
		for _, t := range slices.Sorted(maps.Keys(p.Subtests[pkg])) {
			for _, sub := range p.Subtests[pkg][t] {
				fmt.Fprintf(h, "u %s %s %s\n", pkg, t, sub)
			}
		}
	}
	for _, pkg := range p.TestMain {
		fmt.Fprintf(h, "m %s\n", pkg)
	}
	fmt.Fprintf(h, "w %v\n", p.WholeTests)
	for _, m := range p.Modules {
		for _, pkg := range m.Packages {
			fmt.Fprintf(h, "d %s %s\n", m.Dir, pkg)
		}
	}
	if p.Selection != nil {
		fmt.Fprintf(h, "s %s\n", p.Selection.Digest)
	}
	if p.Narrowed != "" {
		fmt.Fprintf(h, "n %s\n", p.Narrowed)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// Bytes encodes the plan as indented JSON; the same plan, its Run included, gives the same bytes.
func (p Plan) Bytes() ([]byte, error) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// ID is the digest of the plan file's bytes, which every shard record carries.
func ID(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ParsePlan reads a plan file and refuses one whose listing does not match its digest or whose shards do not
// cover its units exactly once.
func ParsePlan(data []byte) (Plan, error) {
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return Plan{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if p.Schema != Schema {
		return Plan{}, fmt.Errorf("%w: schema %d, this vtc reads %d", ErrInvalid, p.Schema, Schema)
	}
	if got := digest(p); got != p.Digest {
		return Plan{}, fmt.Errorf("%w: the listing does not match its digest %s", ErrInvalid, p.Digest)
	}
	seen := map[string]int{}
	for i, s := range p.Shards {
		if s.Index != i {
			return Plan{}, fmt.Errorf("%w: shard %d is at position %d", ErrInvalid, s.Index, i)
		}
		for _, u := range s.Units {
			seen[u]++
		}
	}
	for _, u := range p.units() {
		if seen[u] != 1 {
			return Plan{}, fmt.Errorf("%w: unit %q is in %d shards", ErrInvalid, u, seen[u])
		}
		delete(seen, u)
	}
	if len(seen) > 0 {
		return Plan{}, fmt.Errorf("%w: units outside the listing: %s", ErrInvalid, strings.Join(slices.Sorted(maps.Keys(seen)), ", "))
	}
	if err := p.checkModules(); err != nil {
		return Plan{}, err
	}
	return p, nil
}

func (p Plan) units() []string {
	var out []string
	for _, pkg := range p.Listing.Packages {
		if !slices.Contains(p.Cut, pkg) {
			out = append(out, pkg)
			continue
		}
		for _, t := range p.Listing.Tests[pkg] {
			out = append(out, p.testUnits(pkg, t)...)
		}
	}
	return out
}

// Invocation is one go test command of a shard: the packages it names and, for a cut package, the -run pattern.
type Invocation struct {
	Packages []string
	Run      string
	Skip     string
	Tests    []string
	P        int
}

// Invocations returns the go test commands that run shard i: its whole packages in one, longest estimate first so go
// builds and starts them first, then one per cut package.
func (p Plan) Invocations(i int) ([]Invocation, error) {
	if i < 0 || i >= len(p.Shards) {
		return nil, fmt.Errorf("%w: shard %d, the plan has shards 0 to %d", ErrInvalid, i, len(p.Shards)-1)
	}
	var whole []string
	tests := map[string][]string{}
	for _, u := range p.Shards[i].Units {
		pkg, test, isTest := strings.Cut(u, " ")
		if !isTest {
			whole = append(whole, pkg)
			continue
		}
		if _, _, _, isSub := splitUnit(u); isSub {
			continue
		}
		tests[pkg] = append(tests[pkg], test)
	}
	parents := p.splitParents(i)
	var out []Invocation
	if len(whole) > 0 {
		slices.SortStableFunc(whole, func(a, b string) int { return cmp.Compare(p.EstimatesMS[b], p.EstimatesMS[a]) })
		out = append(out, Invocation{Packages: whole})
	}
	for _, pkg := range slices.Sorted(maps.Keys(tests)) {
		out = append(out, Invocation{Packages: []string{pkg}, Run: gotest.RunPattern(tests[pkg]), Tests: tests[pkg]})
	}
	for _, pkg := range slices.Sorted(maps.Keys(parents)) {
		out = append(out, p.subtestInvocations(i, pkg, parents[pkg])...)
	}
	return out, nil
}

// Command returns the shell line that runs inv with go test -json, the flags, the -run pattern and the extra words,
// every word quoted for sh.
func (inv Invocation) Command(flags string, extra ...string) string {
	words := append([]string{"go", "test"}, inv.testWords(flags, extra)...)
	words = append(words, inv.Packages...)
	return quoteJoin(words)
}

// WrapperCommand returns the shell line that runs inv through a wrapper such as vxtest -all: the wrapper's own words, the
// packages, then -- and the same go test words Command passes, every word quoted for sh.
func (inv Invocation) WrapperCommand(wrapper []string, flags string, extra ...string) string {
	words := append(slices.Clone(wrapper), inv.Packages...)
	words = append(words, "--")
	return quoteJoin(append(words, inv.testWords(flags, extra)...))
}

func (inv Invocation) testWords(flags string, extra []string) []string {
	words := append([]string{"-json"}, strings.Fields(flags)...)
	if inv.P > 0 && !hasPFlag(words) {
		words = append(words, "-p", strconv.Itoa(inv.P))
	}
	if inv.Run != "" {
		words = append(words, "-run", inv.Run)
	}
	if inv.Skip != "" {
		words = append(words, "-skip", inv.Skip)
	}
	return append(words, extra...)
}

func quoteJoin(words []string) string {
	for i, w := range words {
		words[i] = Quote(w)
	}
	return strings.Join(words, " ")
}

func hasPFlag(words []string) bool {
	for _, w := range words[1:] {
		name, _, _ := strings.Cut(strings.TrimLeft(w, "-"), "=")
		if strings.HasPrefix(w, "-") && name == "p" {
			return true
		}
	}
	return false
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// Quote returns s as one sh word: unchanged when it holds only safe characters, else single-quoted.
func Quote(s string) string {
	if safeWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Summary is one line on the plan's balance: shards, method, the predicted slowest shard next to ideal_ms,
// and a note when a shard is empty on purpose.
func (p Plan) Summary() string {
	units := len(p.units())
	note := emptyShardNote(p)
	if p.Even {
		return fmt.Sprintf("%d units in %d shards, spread by the size of their test files: no timing is recorded for any of them", units, len(p.Shards)) + note
	}
	line := fmt.Sprintf("%d units in %d shards by %s: predicted slowest shard %s, ideal_ms %s", units, len(p.Shards), p.Method,
		ms(p.PredictedMS), ms(p.IdealMS))
	if p.Single {
		line += fmt.Sprintf(" (with %s of start per shard)", ms(p.StartupMS))
	} else {
		line += fmt.Sprintf(" (with %s of compile, link and start per package)", ms(p.OverheadMS))
	}
	if n := len(p.Unknown); n > 0 {
		line += fmt.Sprintf("; %d never timed, estimated from their package's tests or the median", n)
	}
	return line + note
}

func emptyShardNote(p Plan) string {
	n := 0
	for _, s := range p.Shards {
		if len(s.Units) == 0 {
			n++
		}
	}
	switch n {
	case 0:
		return ""
	case 1:
		return "; 1 shard is empty on purpose"
	default:
		return fmt.Sprintf("; %d shards are empty on purpose", n)
	}
}

func ms(v int64) string {
	return (time.Duration(v) * time.Millisecond).Round(10 * time.Millisecond).String()
}
