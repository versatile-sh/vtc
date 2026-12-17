// Package gotest turns Go packages and their top-level tests into balanced shard commands.
package gotest

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/balance"
)

// DefaultCommand is the shard command template used when Options.Command is empty.
const DefaultCommand = "go test {flags} {packages}"

// ListPattern is the -list pattern that selects every test, fuzz target and example.
const ListPattern = "^Test|^Fuzz|^Example"

// ErrInvalidInput reports options that cannot produce a plan.
var ErrInvalidInput = balance.ErrInvalidInput

// ErrIncomplete reports a plan that misses or repeats a package or a test.
var ErrIncomplete = balance.ErrIncomplete

// Runner runs a command in a directory and returns its standard output.
type Runner interface {
	Run(ctx context.Context, dir, name string, args ...string) ([]byte, error)
}

// Go lists and plans Go tests through an injected Runner.
type Go struct {
	run     Runner
	overlay string
}

// New returns a Go that runs the go tool through r.
func New(r Runner) (*Go, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil runner", ErrInvalidInput)
	}
	return &Go{run: r}, nil
}

// Options describes what to plan: Listed (or Patterns), Times, one of Target or Count, the command, CutTests, the cost of one invocation,
// the Previous layout for Count, and Merges, set when a plan that cuts no package runs as one command, so Count skips the best packing.
type Options struct {
	Dir      string
	Patterns []string
	Listed   []string
	Times    Times
	Target   time.Duration
	Count    int
	Command  string
	Flags    string
	CutTests bool
	Overhead time.Duration
	Previous [][]string
	Merges   bool
}

// PatternBudget is the longest -run or -skip pattern a bucket may carry; a package whose cut needs more stays whole.
var PatternBudget = PatternBudgetFor(runtime.GOOS)

// PatternBudgetFor is the pattern budget on goos: a Windows shell reads 8191 bytes of a command.
func PatternBudgetFor(goos string) int {
	if goos == "windows" {
		return 5 << 10
	}
	return 64 << 10
}

// Shard is one command to run: whole packages, a -run bucket or the -skip remainder of one package; with Plan.Bins,
// Bin is the index of the bin that runs it with the other commands of that bin.
type Shard struct {
	Packages []string
	Tests    []string
	Run      string
	Skip     string
	Cost     time.Duration
	Command  string
	Bin      int
}

// Unsplit names an oversized package that stays whole, and why.
type Unsplit struct {
	Package string
	Reason  string
}

// Plan is the ordered list of shards, the packages left whole and cut by test, and notes on how tests were listed;
// Listing is the one listing it was made from. Bins, when not zero, groups the shards into that many bins (Count).
type Plan struct {
	Dir      string
	Patterns []string
	Shards   []Shard
	Unsplit  []Unsplit
	Notes    []string
	Quality  balance.Quality
	Cut      []string
	Listing  Listing
	Bins     int
	Ideal    time.Duration
}

// Listing is the package universe of one split step, resolved once: every package, the tests of packages cut by test,
// and Narrowed, the packages whose Tests list is a deliberate subset (tests left off it are not missing).
type Listing struct {
	Packages []string
	Tests    map[string][]string
	Narrowed []string
}

// WithOverlay returns a Go that reads test files through the go -overlay file at path, relative to the listing directory.
func (g *Go) WithOverlay(path string) *Go {
	return &Go{run: g.run, overlay: path}
}

// ListPackages returns the import paths that go list resolves for patterns, ./... when none are given.
func (g *Go) ListPackages(ctx context.Context, dir string, patterns []string) ([]string, error) {
	out, err := g.run.Run(ctx, dir, "go", append([]string{"list"}, orAll(patterns)...)...)
	if err != nil {
		return nil, fmt.Errorf("go list %s: %w", strings.Join(orAll(patterns), " "), err)
	}
	var pkgs []string
	for line := range strings.Lines(string(out)) {
		if p := strings.TrimSpace(line); p != "" {
			pkgs = append(pkgs, p)
		}
	}
	return pkgs, nil
}

// ListTests returns the top-level tests, fuzz targets and examples with output that pkg's _test.go files declare, parsed
// without building or running anything; only when those cannot be parsed, every Test, Fuzz or Example word go test -list prints.
func (g *Go) ListTests(ctx context.Context, dir, pkg string) ([]string, error) {
	names, _, err := g.listTests(ctx, dir, pkg, nil)
	return names, err
}

func (g *Go) listTests(ctx context.Context, dir, pkg string, known map[string]testFiles) (names []string, note string, err error) {
	names, why := g.declared(ctx, dir, pkg, known)
	if why == nil {
		return names, "", nil
	}
	out, err := g.run.Run(ctx, dir, "go", "test", "-list", ListPattern, pkg)
	if err != nil {
		return nil, "", fmt.Errorf("list tests of %s: %w", pkg, err)
	}
	note = fmt.Sprintf("tests listed by go test -list, which builds and runs the test binary, because its test files cannot be parsed, so a word its init or TestMain prints may count as a test: %v", why)
	seen := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		name := strings.TrimSpace(line)
		if strings.ContainsAny(name, " \t") || seen[name] {
			continue
		}
		if strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Fuzz") || strings.HasPrefix(name, "Example") {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names, note, nil
}

// Plan packs whole packages by recorded time; with CutTests it also cuts each package over the target by top-level test.
// A package over the target that stays whole is named in Plan.Unsplit; with no listed package the plan has no shard.
func (g *Go) Plan(ctx context.Context, opts Options) (Plan, error) {
	tmpl := opts.Command
	if tmpl == "" {
		tmpl = DefaultCommand
	}
	if !strings.Contains(tmpl, "{packages}") {
		return Plan{}, fmt.Errorf("%w: command %q has no {packages}", ErrInvalidInput, tmpl)
	}
	pkgs := opts.Listed
	if pkgs == nil {
		var err error
		if pkgs, err = g.ListPackages(ctx, opts.Dir, opts.Patterns); err != nil {
			return Plan{}, err
		}
	}
	listing := Listing{Packages: slices.Clone(pkgs), Tests: map[string][]string{}}
	if len(pkgs) == 0 {
		return Plan{Dir: opts.Dir, Patterns: slices.Clone(opts.Patterns), Listing: listing}, nil
	}
	if opts.Count > 0 {
		return g.planCount(ctx, opts, tmpl, pkgs)
	}
	units := make([]balance.Unit, len(pkgs))
	for i, p := range pkgs {
		units[i] = packageUnit(p, opts.Times)
	}
	split, err := balance.Split(units, balance.Options{Target: opts.Target, Count: opts.Count})
	if err != nil {
		return Plan{}, fmt.Errorf("balance packages: %w", err)
	}
	plan := Plan{Dir: opts.Dir, Patterns: slices.Clone(opts.Patterns), Listing: listing}
	var known map[string]testFiles
	if opts.CutTests {
		var oversized []string
		for _, s := range split.Shards {
			if s.Oversized {
				oversized = append(oversized, s.IDs[0])
			}
		}
		known = g.testFilesOf(ctx, opts.Dir, oversized)
	}
	for _, s := range split.Shards {
		if !s.Oversized {
			plan.Shards = append(plan.Shards, Shard{Packages: s.IDs, Cost: s.Cost})
			continue
		}
		pkg := s.IDs[0]
		if !opts.CutTests {
			plan.Shards = append(plan.Shards, Shard{Packages: s.IDs, Cost: s.Cost})
			plan.Unsplit = append(plan.Unsplit, Unsplit{Package: pkg, Reason: fmt.Sprintf("over target, whole (est %s)", s.Cost.Round(time.Millisecond))})
			continue
		}
		buckets, tests, reason, note := g.buckets(ctx, opts, pkg, known)
		if note != "" {
			plan.Notes = append(plan.Notes, pkg+": "+note)
		}
		if reason != "" {
			plan.Shards = append(plan.Shards, Shard{Packages: s.IDs, Cost: s.Cost})
			plan.Unsplit = append(plan.Unsplit, Unsplit{Package: pkg, Reason: "over target, whole: " + reason})
			continue
		}
		plan.Cut = append(plan.Cut, pkg)
		plan.Listing.Tests[pkg] = tests
		plan.Shards = append(plan.Shards, buckets...)
	}
	var costs []time.Duration
	for i := range plan.Shards {
		plan.Shards[i].Command = render(tmpl, plan.Shards[i], opts)
		if plan.Shards[i].Skip == "" {
			costs = append(costs, plan.Shards[i].Cost)
		}
	}
	slices.SortStableFunc(plan.Shards, func(a, b Shard) int {
		if a.Cost != b.Cost {
			if a.Cost > b.Cost {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Command, b.Command)
	})
	plan.Quality = balance.Measure(costs)
	return plan, nil
}

// VerifyPlan re-lists packages and tests and fails unless every one runs in exactly one shard.
// Known limit: -run buckets miss TestMain-only differences and run-time test names; benchmarks are out of scope.
func (g *Go) VerifyPlan(ctx context.Context, plan Plan) error {
	pkgs, err := g.ListPackages(ctx, plan.Dir, plan.Patterns)
	if err != nil {
		return err
	}
	listed := map[string]bool{}
	for _, p := range pkgs {
		listed[p] = true
	}
	whole := map[string]int{}
	parts := map[string][]Shard{}
	for _, s := range plan.Shards {
		switch {
		case s.Run == "" && s.Skip == "":
			for _, p := range s.Packages {
				whole[p]++
			}
			continue
		}
		if len(s.Packages) != 1 {
			return fmt.Errorf("%w: a test bucket must name one package, got %v", ErrIncomplete, s.Packages)
		}
		parts[s.Packages[0]] = append(parts[s.Packages[0]], s)
	}
	var missing, doubled, unexpected []string
	for _, p := range pkgs {
		n := whole[p]
		if len(parts[p]) > 0 {
			n++
		}
		switch {
		case n == 0:
			missing = append(missing, p)
		case n > 1:
			doubled = append(doubled, p)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(whole)) {
		if !listed[p] {
			unexpected = append(unexpected, p)
		}
	}
	cut := slices.DeleteFunc(slices.Sorted(maps.Keys(parts)), func(p string) bool { return !listed[p] })
	known := g.testFilesOf(ctx, plan.Dir, cut)
	for _, p := range slices.Sorted(maps.Keys(parts)) {
		if !listed[p] {
			if whole[p] == 0 {
				unexpected = append(unexpected, p)
			}
			continue
		}
		m, d, u, err := g.verifyBuckets(ctx, plan.Dir, p, parts[p], known)
		if err != nil {
			return err
		}
		missing, doubled, unexpected = append(missing, m...), append(doubled, d...), append(unexpected, u...)
	}
	return balance.Problem(missing, doubled, unexpected)
}

func (g *Go) verifyBuckets(ctx context.Context, dir, pkg string, buckets []Shard, known map[string]testFiles) (missing, doubled, unexpected []string, err error) {
	tests, _, err := g.listTests(ctx, dir, pkg, known)
	if err != nil {
		return nil, nil, nil, err
	}
	patterns := make([]*regexp.Regexp, len(buckets))
	for i, b := range buckets {
		pattern := b.Run
		if b.Skip != "" {
			pattern = b.Skip
		}
		if patterns[i], err = regexp.Compile(pattern); err != nil {
			return nil, nil, nil, fmt.Errorf("%w: bucket of %s has a bad pattern: %w", ErrIncomplete, pkg, err)
		}
	}
	listed := map[string]bool{}
	for _, name := range tests {
		listed[name] = true
		n := 0
		for i, re := range patterns {
			if re.MatchString(name) == (buckets[i].Skip == "") {
				n++
			}
		}
		switch {
		case n == 0:
			missing = append(missing, pkg+"."+name)
		case n > 1:
			doubled = append(doubled, pkg+"."+name)
		}
	}
	named := map[string]int{}
	for _, b := range buckets {
		for _, name := range b.Tests {
			named[name]++
		}
	}
	for _, name := range slices.Sorted(maps.Keys(named)) {
		switch {
		case !listed[name]:
			unexpected = append(unexpected, pkg+"."+name)
		case named[name] > 1 && !slices.Contains(doubled, pkg+"."+name):
			doubled = append(doubled, pkg+"."+name)
		}
	}
	return missing, doubled, unexpected, nil
}

func (g *Go) buckets(ctx context.Context, opts Options, pkg string, known map[string]testFiles) ([]Shard, []string, string, string) {
	tests, note, err := g.listTests(ctx, opts.Dir, pkg, known)
	if err != nil {
		return nil, nil, err.Error(), note
	}
	if len(tests) == 0 {
		return nil, nil, "no tests listed", note
	}
	skip := RunPattern(tests)
	if len(skip) > PatternBudget {
		return nil, nil, fmt.Sprintf("its test names need a %d-byte -skip pattern, over the %d-byte budget", len(skip), PatternBudget), note
	}
	recorded := opts.Times.Tests[pkg]
	units := make([]balance.Unit, len(tests))
	for i, name := range tests {
		d, ok := recorded[name]
		units[i] = balance.Unit{ID: name, Cost: d, Known: ok}
	}
	split, err := balance.Split(units, balance.Options{Target: opts.Target, Count: opts.Count})
	if err != nil {
		return nil, nil, err.Error(), note
	}
	if len(split.Shards) < 2 {
		return nil, nil, "one test bucket", note
	}
	out := make([]Shard, len(split.Shards), len(split.Shards)+1)
	for i, s := range split.Shards {
		out[i] = Shard{Packages: []string{pkg}, Tests: s.IDs, Run: RunPattern(s.IDs), Cost: s.Cost}
	}
	return append(out, Shard{Packages: []string{pkg}, Skip: skip}), tests, "", note
}

// RunPattern returns an anchored -run pattern that matches exactly the given top-level names.
func RunPattern(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = regexp.QuoteMeta(n)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

// SubtestPattern matches the subtests subs of test for -run or -skip, all children of one parent path ("a/b" under "a"):
// go test matches each "/" element against one level of the name, so as -skip it leaves the parents running.
func SubtestPattern(test string, subs []string) string {
	out := "^" + regexp.QuoteMeta(test) + "$/"
	leaves := make([]string, len(subs))
	for i, s := range subs {
		dir, leaf, below := "", s, false
		if j := strings.LastIndex(s, "/"); j >= 0 {
			dir, leaf, below = s[:j], s[j+1:], true
		}
		if i == 0 && below {
			for _, c := range strings.Split(dir, "/") {
				out += "^" + regexp.QuoteMeta(c) + "$/"
			}
		}
		leaves[i] = leaf
	}
	return out + RunPattern(leaves)
}

func packageUnit(pkg string, t Times) balance.Unit {
	if d, ok := t.Packages[pkg]; ok {
		return balance.Unit{ID: pkg, Cost: d, Known: true}
	}
	tests, ok := t.Tests[pkg]
	if !ok || len(tests) == 0 {
		return balance.Unit{ID: pkg}
	}
	var sum time.Duration
	for _, d := range tests {
		sum += d
	}
	return balance.Unit{ID: pkg, Cost: sum, Known: true}
}

func render(tmpl string, s Shard, opts Options) string {
	flags := opts.Flags
	if s.Run != "" {
		flags = strings.TrimSpace(flags + " -run " + shellQuote(s.Run))
	}
	if s.Skip != "" {
		flags = strings.TrimSpace(flags + " -skip " + shellQuote(s.Skip))
	}
	args := make([]string, 0, len(s.Packages))
	for _, p := range s.Packages {
		args = append(args, shellQuote(p))
	}
	return fill(tmpl, flags, strings.Join(args, " "))
}

func fill(tmpl, flags, packages string) string {
	if flags == "" {
		tmpl = strings.ReplaceAll(tmpl, "{flags} ", "")
	}
	tmpl = strings.ReplaceAll(tmpl, "{flags}", flags)
	return strings.ReplaceAll(tmpl, "{packages}", packages)
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

func shellQuote(s string) string {
	if safeWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func orAll(patterns []string) []string {
	if len(patterns) == 0 {
		return []string{"./..."}
	}
	return patterns
}

// Ran is what one shard ran: every package it reported a result for and the top-level tests it ran in each.
type Ran struct {
	Packages []string
	Tests    map[string][]string
}

// CheckRan fails unless each package of the frozen listing ran in exactly one shard and no shard ran a package outside
// it; a package in cut or Narrowed, or reported by several shards, must run each listed test once and no listed test twice.
func CheckRan(listing Listing, ran []Ran, cut []string) error {
	shardsOf := map[string][]int{}
	for i, r := range ran {
		for _, p := range slices.Compact(slices.Sorted(slices.Values(r.Packages))) {
			shardsOf[p] = append(shardsOf[p], i)
		}
	}
	var missing, doubled, unexpected []string
	planned := make(map[string]bool, len(listing.Packages))
	for _, p := range listing.Packages {
		planned[p] = true
		tests, listed := listing.Tests[p]
		narrowed := slices.Contains(listing.Narrowed, p)
		switch {
		case len(shardsOf[p]) == 0:
			missing = append(missing, p)
		case len(shardsOf[p]) == 1 && !slices.Contains(cut, p) && !narrowed:
		case !listed && !narrowed:
			doubled = append(doubled, p)
		default:
			m, d := checkTests(pkgTests(p, shardsOf[p], ran), p, tests)
			missing, doubled = append(missing, m...), append(doubled, d...)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(shardsOf)) {
		if !planned[p] {
			unexpected = append(unexpected, p)
		}
	}
	return balance.Problem(missing, doubled, unexpected)
}

func pkgTests(pkg string, shards []int, ran []Ran) map[string]int {
	where := map[string]int{}
	for _, i := range shards {
		for _, name := range ran[i].Tests[pkg] {
			where[name]++
		}
	}
	return where
}

func checkTests(where map[string]int, pkg string, tests []string) (missing, doubled []string) {
	for _, name := range tests {
		switch where[name] {
		case 0:
			missing = append(missing, pkg+"."+name)
		case 1:
		default:
			doubled = append(doubled, pkg+"."+name)
		}
	}
	return missing, doubled
}
