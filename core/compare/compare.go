// Package compare proves parity of two runs of the same gate on the same tree: each step must be in both, with the
// same commands, status and exit code; a split step must agree whole, test by test and package by package.
package compare

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const listed = 5

// Group is what the results files of one split step held in one run: every test and package result, and the steps whose file is missing.
type Group struct {
	Tests    []port.TestResult
	Missing  []string
	Packages []port.TestResult
}

// Options relaxes what a comparison requires; AllowDifferentTree accepts runs of different heads or trees, said in the notes.
type Options struct {
	AllowDifferentTree bool
}

// Tests holds the groups of each run, keyed by the id of the split step.
type Tests struct {
	A, B map[string]Group
}

// Runs compares a and b step by step with the default options.
func Runs(a, b schema.Report, tests Tests) port.Comparison {
	return RunsWith(a, b, tests, Options{})
}

// RunsWith compares the runs as a whole, then step by step, in the step order of a followed by the steps only b has.
func RunsWith(a, b schema.Report, tests Tests, opts Options) port.Comparison {
	partsA, orderA := group(a.Steps)
	partsB, orderB := group(b.Steps)
	c := port.Comparison{A: a.Name, B: b.Name}
	reasons, notes := runs(a, b, opts)
	c.Notes = notes
	if timedOut(a) || timedOut(b) {
		c.Notes = append(c.Notes, TimeNote)
	}
	if len(reasons) > 0 {
		c.Rows = append(c.Rows, port.Row{ID: "run", Reason: strings.Join(reasons, "; ")})
	}
	for _, key := range append(orderA, slices.DeleteFunc(slices.Clone(orderB), func(k string) bool { return partsA[k] != nil })...) {
		pa, pb := partsA[key], partsB[key]
		switch {
		case pb == nil:
			c.Rows = append(c.Rows, port.Row{ID: key, Reason: "only in " + a.Name})
		case pa == nil:
			c.Rows = append(c.Rows, port.Row{ID: key, Reason: "only in " + b.Name})
		case refuse(a.Name, b.Name, pa, pb) != "":
			c.Rows = append(c.Rows, port.Row{ID: key, Reason: refuse(a.Name, b.Name, pa, pb)})
		case split(pa) || split(pb):
			c.Rows = append(c.Rows, splitRow(key, a.Name, b.Name, pa, pb, tests.A[key], tests.B[key]))
		default:
			c.Rows = append(c.Rows, step(pa[0], pb[0]))
		}
	}
	return c
}

func runs(a, b schema.Report, opts Options) (reasons, notes []string) {
	for _, r := range []schema.Report{a, b} {
		switch r.Status {
		case "":
			reasons = append(reasons, fmt.Sprintf("run %s did not finish: it is still running, or shinsoku was stopped before it wrote the result", r.Name))
		case schema.StatusCancelled:
			reasons = append(reasons, fmt.Sprintf("run %s was cancelled, so not every step ran to its end", r.Name))
		case schema.StatusPassed, schema.StatusFailed:
		default:
			reasons = append(reasons, fmt.Sprintf("run %s is incomplete (status %q)", r.Name, r.Status))
		}
	}
	for _, r := range []schema.Report{a, b} {
		if r.Git != nil && strings.HasPrefix(r.Git.EndTree, schema.Unhashable) {
			reasons = append(reasons, fmt.Sprintf("the tree of run %s could not be hashed when its steps ended (%s), so a change during the run cannot be ruled out", r.Name, strings.TrimPrefix(r.Git.EndTree, schema.Unhashable)))
		} else if r.Git != nil && r.Git.EndTree != "" && r.Git.EndTree != r.Git.Tree {
			reasons = append(reasons, fmt.Sprintf("the tree changed during run %s: tree %s at the start, %s at the end (a step wrote, removed or edited a file the tree covers; tests that modify the module tree are outside the claim)", r.Name, orNone(r.Git.Tree), r.Git.EndTree))
		}
	}
	if a.Gate != b.Gate {
		reasons = append(reasons, fmt.Sprintf("gate %s vs %s", a.Gate, b.Gate))
	}
	if why := InputsDiff(a.Inputs, b.Inputs); why != "" {
		reasons = append(reasons, why)
	}
	if why := TreeDiff(a.Git, b.Git); why != "" {
		if opts.AllowDifferentTree {
			notes = append(notes, "accepted by --allow-different-tree: "+why)
		} else {
			reasons = append(reasons, why+" (fix: compare runs of one tree in a git repository; ignore generated files; or pass --allow-different-tree)")
		}
	}
	return reasons, notes
}

// InputsDiff says why two inputs hashes (toolchain, go env and step env) do not prove the same inputs, or is empty when they do.
func InputsDiff(a, b string) string {
	switch {
	case a == "" || b == "":
		return "a run did not record its toolchain and environment, so they cannot be proved the same"
	case a != b:
		return fmt.Sprintf("the runs saw another toolchain or environment (go version, go env or step env): inputs %s vs %s", a, b)
	}
	return ""
}

// TreeDiff says why two git states do not prove the same files (head, tree hash and dirty flag), or is empty when they do.
func TreeDiff(a, b *schema.Git) string {
	switch {
	case a == nil && b == nil:
		return "neither run is in a git repository, so their trees cannot be proved the same"
	case a == nil || b == nil:
		return "only one run recorded its git state"
	case a.Tree == "" || b.Tree == "":
		return fmt.Sprintf("the tree of a run could not be hashed: tree %s vs %s", orNone(a.Tree), orNone(b.Tree))
	case a.Head != b.Head || a.Tree != b.Tree || a.Dirty != b.Dirty:
		return fmt.Sprintf("the runs saw different files: head %s tree %s dirty %t vs head %s tree %s dirty %t", orNone(a.Head), a.Tree, a.Dirty, orNone(b.Head), b.Tree, b.Dirty)
	}
	return ""
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// NotComparable says why a step record proves nothing about its command, or is empty: cancelled, timed out, or stopped.
func NotComparable(s schema.StepRun) string {
	switch {
	case s.Status == schema.StatusCancelled || s.Status == schema.StatusTimedOut:
		return string(s.Status)
	case s.Stopped:
		return "skipped because the run stopped"
	}
	return ""
}

func refuse(nameA, nameB string, pa, pb []schema.StepRun) string {
	var out []string
	for _, side := range []struct {
		name  string
		parts []schema.StepRun
	}{{nameA, pa}, {nameB, pb}} {
		for _, p := range side.parts {
			if why := NotComparable(p); why != "" {
				out = append(out, fmt.Sprintf("%s %s in %s", p.ID, why, side.name))
			}
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "not comparable: " + strings.Join(out, ", ")
}

// TimeNote says why a timed-out step is never SAME: time limits are outside the parity claim.
const TimeNote = "time limits are outside the parity claim: a timed-out step is not comparable, never SAME; a parallel run may pass where the serial one timed out because it is faster, or time out where the serial one passed because its shards spend one budget and, with fewer jobs than go test runs packages at once, run one after another"

func timedOut(r schema.Report) bool {
	return slices.ContainsFunc(r.Steps, func(s schema.StepRun) bool { return s.Status == schema.StatusTimedOut })
}

// Same reports whether every row of c is the same.
func Same(c port.Comparison) bool {
	for _, r := range c.Rows {
		if !r.Same {
			return false
		}
	}
	return true
}

func group(steps []schema.StepRun) (map[string][]schema.StepRun, []string) {
	parts := map[string][]schema.StepRun{}
	var order []string
	for _, s := range steps {
		key := s.ID
		if s.SplitOf != "" {
			key = s.SplitOf
		}
		if parts[key] == nil {
			order = append(order, key)
		}
		parts[key] = append(parts[key], s)
	}
	return parts, order
}

func split(parts []schema.StepRun) bool {
	return slices.ContainsFunc(parts, func(s schema.StepRun) bool { return s.Splitter != "" })
}

func step(a, b schema.StepRun) port.Row {
	row := port.Row{ID: a.ID}
	switch {
	case !slices.Equal(a.Run, b.Run):
		row.Reason = "commands differ"
	case a.Status != b.Status:
		row.Reason = fmt.Sprintf("status %s vs %s", a.Status, b.Status)
	case a.ExitCode != b.ExitCode:
		row.Reason = fmt.Sprintf("exit code %d vs %d", a.ExitCode, b.ExitCode)
	default:
		row.Same = true
	}
	return row
}

func outcome(parts []schema.StepRun) (schema.Status, string) {
	var failed []string
	skipped, unaffected := 0, 0
	status := schema.StatusPassed
	for _, p := range parts {
		switch p.Status {
		case schema.StatusPassed:
		case schema.StatusUnaffected:
			unaffected++
		case schema.StatusSkipped:
			skipped++
		default:
			failed = append(failed, p.ID)
			status = schema.StatusFailed
		}
	}
	if unaffected == len(parts) {
		return schema.StatusUnaffected, ""
	}
	if skipped == len(parts) {
		return schema.StatusSkipped, ""
	}
	if skipped > 0 && status == schema.StatusPassed {
		return schema.StatusFailed, "some shards skipped"
	}
	if len(failed) > 0 && len(parts) > 1 {
		return status, strings.Join(failed, ",") + " did not pass"
	}
	return status, ""
}

func splitRow(key, nameA, nameB string, pa, pb []schema.StepRun, ga, gb Group) port.Row {
	row := port.Row{ID: key}
	sa, whyA := outcome(pa)
	sb, whyB := outcome(pb)
	var problems []string
	if sa != sb {
		problems = append(problems, fmt.Sprintf("%s vs %s", describe(sa, whyA), describe(sb, whyB)))
	}
	if sa == sb && (sa == schema.StatusSkipped || sa == schema.StatusUnaffected) {
		row.Same = true
		return row
	}
	if wa, wb := whole(pa), whole(pb); !slices.Equal(wa, wb) {
		problems = append(problems, fmt.Sprintf("unsplit command %q vs %q", strings.Join(wa, "; "), strings.Join(wb, "; ")))
	}
	if m := ran(pa, ga.Missing); len(m) > 0 {
		problems = append(problems, fmt.Sprintf("no test results for %s in %s", strings.Join(m, ","), nameA))
	}
	if m := ran(pb, gb.Missing); len(m) > 0 {
		problems = append(problems, fmt.Sprintf("no test results for %s in %s", strings.Join(m, ","), nameB))
	}
	problems = append(problems, diffPackages(nameA, nameB, ga.Packages, gb.Packages)...)
	problems = append(problems, diffTests(nameA, nameB, ga.Tests, gb.Tests)...)
	if len(problems) > 0 {
		row.Reason = strings.Join(problems, "; ")
		return row
	}
	row.Same = true
	row.Detail = fmt.Sprintf("%s, %s vs %s, %s agree", sa, plural(len(pa), "part"), plural(len(pb), "part"), plural(len(ga.Tests), "test"))
	for _, side := range []struct {
		name string
		g    Group
	}{{nameA, ga}, {nameB, gb}} {
		if c := cached(side.g.Packages); len(c) > 0 {
			row.Detail += fmt.Sprintf("; %s replayed from go's test cache in %s (%s): for them this agreement is a replay of an earlier run, not a run, so prove with -count=1", plural(len(c), "package"), side.name, names(c))
		}
	}
	return row
}

func cached(results []port.TestResult) []string {
	var out []string
	for _, r := range results {
		if r.Cached && !slices.Contains(out, r.Name) {
			out = append(out, r.Name)
		}
	}
	slices.Sort(out)
	return out
}

func whole(parts []schema.StepRun) []string {
	for _, p := range parts {
		if len(p.Whole) > 0 {
			return p.Whole
		}
		if p.SplitOf == p.ID && p.Splitter != "" {
			return p.Run
		}
	}
	return nil
}

func ran(parts []schema.StepRun, missing []string) []string {
	var out []string
	for _, id := range missing {
		for _, p := range parts {
			if p.ID == id && p.ExitCode != schema.NoExit && (p.Status == schema.StatusPassed || p.Status == schema.StatusFailed) {
				out = append(out, id)
			}
		}
	}
	return out
}

var packageRank = map[string]int{"no-tests": 1, "pass": 2, "fail": 3, "build-failed": 4}

// Packages returns the result of each package, the worst one when a package reports several.
func Packages(results []port.TestResult) map[string]string {
	out := map[string]string{}
	for _, r := range results {
		if packageRank[r.Result] > packageRank[out[r.Name]] {
			out[r.Name] = r.Result
		}
	}
	return out
}

func diffPackages(nameA, nameB string, a, b []port.TestResult) []string {
	pa, pb := Packages(a), Packages(b)
	var onlyA, onlyB, differ []string
	for _, name := range slices.Sorted(maps.Keys(pa)) {
		other, ok := pb[name]
		switch {
		case !ok:
			onlyA = append(onlyA, name)
		case other != pa[name]:
			differ = append(differ, fmt.Sprintf("%s %s vs %s", name, pa[name], other))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(pb)) {
		if _, ok := pa[name]; !ok {
			onlyB = append(onlyB, name)
		}
	}
	var out []string
	if len(onlyA) > 0 {
		out = append(out, "packages only in "+nameA+": "+names(onlyA))
	}
	if len(onlyB) > 0 {
		out = append(out, "packages only in "+nameB+": "+names(onlyB))
	}
	if len(differ) > 0 {
		out = append(out, "package result differs: "+names(differ))
	}
	return out
}

func describe(s schema.Status, why string) string {
	if why == "" {
		return string(s)
	}
	return fmt.Sprintf("%s (%s)", s, why)
}

func diffTests(nameA, nameB string, a, b []port.TestResult) []string {
	ra, rb := results(a), results(b)
	var counts, onlyA, onlyB, differ []string
	for _, name := range slices.Sorted(maps.Keys(ra)) {
		other, ok := rb[name]
		switch {
		case !ok:
			onlyA = append(onlyA, name)
		case len(ra[name]) != len(other):
			counts = append(counts, fmt.Sprintf("%s %d vs %d", name, len(ra[name]), len(other)))
		case !slices.Equal(ra[name], other):
			differ = append(differ, fmt.Sprintf("%s %s vs %s", name, strings.Join(ra[name], ","), strings.Join(other, ",")))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(rb)) {
		if _, ok := ra[name]; !ok {
			onlyB = append(onlyB, name)
		}
	}
	var out []string
	for _, p := range []struct {
		label string
		names []string
	}{
		{"only in " + nameA, onlyA},
		{"only in " + nameB, onlyB},
		{"ran a different number of times", counts},
		{"result differs", differ},
	} {
		if len(p.names) > 0 {
			out = append(out, p.label+": "+names(p.names))
		}
	}
	return out
}

func results(tests []port.TestResult) map[string][]string {
	out := make(map[string][]string, len(tests))
	for _, t := range tests {
		out[t.Name] = append(out[t.Name], t.Result)
	}
	for _, r := range out {
		slices.Sort(r)
	}
	return out
}

func names(list []string) string {
	if len(list) <= listed {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(list[:listed], ", "), len(list)-listed)
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
