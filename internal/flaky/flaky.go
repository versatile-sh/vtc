// Package flaky reruns each failed top-level test alone and labels it.
// A label never changes the run verdict: a failure stays a failure.
package flaky

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	// LabelFailing means every isolated rerun failed, or the package did not build, or a panic killed the test binary.
	// Reason says which, when the test was not simply failing on every rerun.
	LabelFailing = "failing"
	// LabelFlaky means the test passed at least once and failed at least once, counting the original run.
	// Every isolated rerun passing is LabelPassesAlone instead: that failure did not come back alone.
	LabelFlaky = "flaky"
	// LabelPassesAlone means every isolated rerun passed.
	// The original failure is likely from test order or company, and the verdict stays fail.
	LabelPassesAlone = "passes-alone"
	// LabelNotRechecked means the time budget or cancellation stopped the rerun before it finished.
	// The original failure is unchanged.
	LabelNotRechecked = "not rechecked"

	// VerdictFail is the report verdict whenever the input streams show a failure.
	// Labels never replace it.
	VerdictFail = "fail"
	// VerdictPass is the report verdict when the streams show no failure.
	VerdictPass = "pass"

	defaultRepeats = 3
	defaultBudget  = 2 * time.Minute
)

// Runner runs one go test invocation and returns its combined output.
// A non-zero test exit comes back as the error together with that output.
type Runner interface {
	Run(ctx context.Context, dir string, args []string, env []string) ([]byte, error)
}

// Options configures the isolated reruns. Zero Repeats, Parallel and Budget mean 3, GOMAXPROCS and 2 minutes.
// Flags are the original go test flags, such as -race and -tags; Now is required when a test is rerun.
type Options struct {
	Root     string
	Flags    []string
	Repeats  int
	Parallel int
	Budget   time.Duration
	Now      func() time.Time
	Runner   Runner
	Env      []string
}

// Item is the label of one failed top-level test, or of a package that did not build.
// Passed and Failed count isolated reruns only; the original failure is not included in them.
type Item struct {
	Package string `json:"package"`
	Name    string `json:"name,omitempty"`
	Label   string `json:"label"`
	Reason  string `json:"reason,omitempty"`
	Passed  int    `json:"passed"`
	Failed  int    `json:"failed"`
	Runs    int    `json:"runs"`
}

// Report is the labelled failures of one run. Verdict stays fail when the input run failed.
type Report struct {
	Verdict string `json:"verdict"`
	Tests   []Item `json:"tests"`
}

// Text renders a verdict line and one row per labelled test.
func (r Report) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "verdict: %s\n", r.Verdict)
	if len(r.Tests) == 0 {
		return b.String()
	}
	pkgW, nameW, labelW := len("PACKAGE"), len("TEST"), len("LABEL")
	for _, it := range r.Tests {
		pkgW = max(pkgW, len(it.Package))
		nameW = max(nameW, len(rowName(it)))
		labelW = max(labelW, len(it.Label))
	}
	fmt.Fprintf(&b, "%-*s  %-*s  %-*s  %s\n", pkgW, "PACKAGE", nameW, "TEST", labelW, "LABEL", "DETAIL")
	for _, it := range r.Tests {
		fmt.Fprintf(&b, "%-*s  %-*s  %-*s  %s\n", pkgW, it.Package, nameW, rowName(it), labelW, it.Label, rowDetail(it))
	}
	return b.String()
}

// JSON renders the report as indented JSON.
func (r Report) JSON() ([]byte, error) {
	if r.Tests == nil {
		r.Tests = []Item{}
	}
	return json.MarshalIndent(r, "", "  ")
}

// Recheck reads go test -json streams from a failed run and reruns each failed top-level test in Root.
// Subtests fold into their parent; packages run in parallel and the tests of one package run one at a time.
func Recheck(ctx context.Context, streams []io.Reader, opt Options) (Report, error) {
	if ctx == nil {
		return Report{}, errors.New("flaky: nil context")
	}
	var events []testEvent
	for _, stream := range streams {
		if stream == nil {
			return Report{}, errors.New("flaky: nil stream")
		}
		part, err := readEvents(stream)
		if err != nil {
			return Report{}, err
		}
		events = append(events, part...)
	}
	jobs, extras, failed := collect(events)
	report := Report{Verdict: VerdictPass, Tests: append([]Item{}, extras...)}
	if failed || len(extras) > 0 {
		report.Verdict = VerdictFail
	}
	if len(jobs) == 0 {
		if report.Tests == nil {
			report.Tests = []Item{}
		}
		slices.SortFunc(report.Tests, compareItems)
		return report, nil
	}
	if opt.Now == nil {
		return Report{}, errors.New("flaky: nil clock")
	}
	opt = opt.normalized()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &checker{
		root:     opt.Root,
		flags:    opt.Flags,
		repeats:  opt.Repeats,
		now:      opt.Now,
		runner:   opt.Runner,
		env:      opt.Env,
		deadline: opt.Now().Add(opt.Budget),
		cancel:   cancel,
	}
	if opt.Root == "" {
		c.root = "."
	}
	groups := groupsOf(jobs)
	if err := c.run(ctx, groups, opt.Parallel); err != nil {
		report.Tests = append(report.Tests, c.items...)
		slices.SortFunc(report.Tests, compareItems)
		return report, err
	}
	report.Tests = append(report.Tests, c.items...)
	if report.Tests == nil {
		report.Tests = []Item{}
	}
	slices.SortFunc(report.Tests, compareItems)
	return report, nil
}

func (o Options) normalized() Options {
	if o.Repeats <= 0 {
		o.Repeats = defaultRepeats
	}
	if o.Parallel <= 0 {
		o.Parallel = runtime.GOMAXPROCS(0)
	}
	if o.Budget <= 0 {
		o.Budget = defaultBudget
	}
	if o.Runner == nil {
		o.Runner = commandRunner{}
	}
	if o.Root == "" {
		o.Root = "."
	}
	return o
}

func rowName(it Item) string {
	if it.Name == "" {
		return "(build)"
	}
	return it.Name
}

func rowDetail(it Item) string {
	counts := fmt.Sprintf("passed %d, failed %d, runs %d", it.Passed, it.Failed, it.Runs)
	if it.Reason == "" {
		return counts
	}
	if it.Runs == 0 {
		return it.Reason
	}
	return counts + "; " + it.Reason
}

func compareItems(a, b Item) int {
	if a.Package != b.Package {
		return strings.Compare(a.Package, b.Package)
	}
	return strings.Compare(a.Name, b.Name)
}
