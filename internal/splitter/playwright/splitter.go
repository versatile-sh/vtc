// Package playwright is the port.Splitter for Playwright suites: tests packed into shards by recorded time, each shard a --test-list run.
package playwright

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	pw "github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
	"github.com/versatile-sh/vtc/port"
)

// Name is the name the splitter is registered under: split.by in vtc.yml.
const Name = "playwright"

// CoverageName is the select.by that records, on a full run of the step, which application sources each spec exercised.
const CoverageName = Name + "-coverage"

// SelfContained is the promise of a project, as the server option of a split, that its web server depends on nothing but the files of the checkout;
// without it test --cache replays no spec that may ask a server.
const SelfContained = "self-contained"

// RawSuffix is added to a shard's results path to name the directory its coverage records are written to.
const RawSuffix = ".cov"

const (
	resultsEnv   = `PLAYWRIGHT_JSON_OUTPUT_FILE="$VTC_RESULTS"`
	sharedPart   = "shared"
	ownPart      = "shared in its own shards"
	listVar      = `"$l"`
	listSentinel = "\x00list"
	emptyReport  = `printf '{"suites":[]}' > "$VTC_RESULTS"`
	baseCommand  = "npx playwright test"
)

type envRunner interface {
	WithEnv(env map[string]string) pw.Runner
}

// Splitter implements port.Splitter over npx playwright, which it runs through Runner.
type Splitter struct {
	Runner pw.Runner
}

// Options is what a playwright split step asks for: the Playwright arguments, the level, the shared projects, the overheads, the default time of an unknown test
// and the promise SelfContained.
type Options struct {
	Args     []string
	Level    string
	Shared   []string
	Overhead pw.Overhead
	Default  time.Duration

	SelfContained bool
}

// ParseOptions reads the split options of a step and refuses a step whose run does not match them, as Whole does.
func ParseOptions(step port.Step) (Options, error) { return parse(step) }

func parse(step port.Step) (Options, error) {
	if step.Split == nil {
		return Options{}, invalid(step.ID, "is not a split step", "add split: to the step")
	}
	o := Options{Overhead: pw.DefaultOverhead}
	for key, vals := range step.Split.Options {
		switch key {
		case "args":
			o.Args = vals
		case "level":
			if len(vals) != 1 {
				return Options{}, invalid(step.ID, "has a level that is not one word", "set level: auto, file or test")
			}
			o.Level = vals[0]
		case "shared":
			o.Shared = vals
		case "server":
			if len(vals) != 1 || vals[0] != SelfContained {
				return Options{}, invalid(step.ID, "has a server that is not "+SelfContained, "set server: "+SelfContained+" only when the web server of the suite depends on nothing but the files of this checkout: no database, no other service")
			}
			o.SelfContained = true
		case "overhead-file", "overhead-worker", "default":
			d, err := time.ParseDuration(strings.Join(vals, ""))
			if len(vals) != 1 || err != nil || d < 0 {
				return Options{}, invalid(step.ID, fmt.Sprintf("has a %s that is not a duration", key), fmt.Sprintf("set %s: 500ms", key))
			}
			switch key {
			case "overhead-file":
				o.Overhead.File = d
			case "overhead-worker":
				o.Overhead.Worker = d
			default:
				o.Default = d
			}
		default:
			return Options{}, invalid(step.ID, fmt.Sprintf("has the unknown playwright option %q", key), "playwright takes args, level, shared, server, overhead-file, overhead-worker and default")
		}
	}
	if err := pw.CheckArgs(o.Args); err != nil {
		return Options{}, invalid(step.ID, err.Error(), "remove the argument: vtc chooses the shard, the reporter and the list itself")
	}
	if want := strings.Join(slices.Concat([]string{baseCommand}, quoteAll(o.Args)), " "); len(step.Run) != 1 || strings.Join(strings.Fields(step.Run[0]), " ") != want {
		return Options{}, invalid(step.ID, "has a run that does not match its split options", "set run: "+want+", so the unsplit run and the shards select the same tests with the same arguments")
	}
	return o, nil
}

// Whole returns run with the JSON and line reporters, the JSON written to $VTC_RESULTS.
func (Splitter) Whole(step port.Step) ([]string, error) {
	o, err := parse(step)
	if err != nil {
		return nil, err
	}
	return []string{resultsEnv + " " + strings.Join(slices.Concat([]string{baseCommand, "--reporter=json,line"}, quoteAll(o.Args)), " ")}, nil
}

// Keeps fails, wrapping ErrInvalid, when the unsplit command of Whole would drop a reporter of the config that may fail the run.
func (s Splitter) Keeps(ctx context.Context, req port.SplitRequest) error {
	dir := filepath.Join(req.Root, req.Step.Dir)
	if v, ok := pw.InstalledVersion(dir); ok && pw.KeepsReporters(v) {
		return nil
	}
	o, err := parse(req.Step)
	if err != nil {
		return err
	}
	t, err := s.tests(req.Step)
	if err != nil {
		return err
	}
	listing, err := t.List(ctx, dir, o.Args)
	if err == nil {
		err = listing.LostReporter(listing.Version)
	}
	if err != nil {
		return fmt.Errorf("step %q: %w: %w", req.Step.ID, port.ErrInvalid, err)
	}
	return nil
}

// Unsplit returns the Clear, Results and Note of the unsplit command of Whole. It fails, wrapping ErrInvalid and a FocusError, when .only marks
// make that command leave tests out; a suite that cannot be listed is left to the command, which fails on it.
func (s Splitter) Unsplit(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	o, err := parse(req.Step)
	if err != nil {
		return port.SplitPlan{}, err
	}
	t, err := s.tests(req.Step)
	if err != nil {
		return port.SplitPlan{}, err
	}
	listing, err := t.List(ctx, filepath.Join(req.Root, req.Step.Dir), o.Args)
	if err != nil {
		return port.SplitPlan{}, ctx.Err()
	}
	out := unsplit(listing)
	if err := listing.LeftOut(); err != nil {
		return out, fmt.Errorf("step %q: %w: %w", req.Step.ID, port.ErrInvalid, err)
	}
	return out, nil
}

func unsplit(l pw.Listing) port.SplitPlan {
	if pw.KeepsReporters(l.Version) {
		return port.SplitPlan{Results: l.ReportPath("json")}
	}
	return port.SplitPlan{Clear: l.ReportPaths(), Note: l.ReportNote("vtc report shows this run, and Playwright 1.63 or later keeps the reporters of the config")}
}

func joinNotes(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + "; " + b
}

func (s Splitter) runner(env map[string]string) pw.Runner {
	if e, ok := s.Runner.(envRunner); ok && len(env) > 0 {
		return e.WithEnv(env)
	}
	return s.Runner
}

func (s Splitter) tests(step port.Step) (*pw.Tests, error) {
	t, err := pw.New(s.runner(step.Env))
	if err != nil {
		return nil, fmt.Errorf("playwright splitter: %w", err)
	}
	return t, nil
}

type planned struct {
	plan    pw.Plan
	listing pw.Listing
}

func (s Splitter) plan(ctx context.Context, req port.SplitRequest) (planned, port.SplitPlan, error) {
	o, err := parse(req.Step)
	if err != nil {
		return planned{}, port.SplitPlan{}, err
	}
	t, err := s.tests(req.Step)
	if err != nil {
		return planned{}, port.SplitPlan{}, err
	}
	dir := filepath.Join(req.Root, req.Step.Dir)
	listing, err := t.List(ctx, dir, o.Args)
	if err != nil {
		return planned{}, port.SplitPlan{}, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	version, supported, err := t.Support(ctx, dir, listing)
	if err != nil {
		return planned{}, port.SplitPlan{}, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	if err := listing.LostReporter(version); err != nil {
		return planned{}, port.SplitPlan{}, fmt.Errorf("step %q: %w: %w", req.Step.ID, port.ErrInvalid, err)
	}
	if len(req.Only) > 0 {
		listing.Tests = slices.DeleteFunc(listing.Tests, func(test pw.Test) bool {
			return !slices.Contains(req.Only, test.ID) && !slices.Contains(o.Shared, test.Project)
		})
	}
	if err := listing.LeftOut(); err != nil {
		return planned{}, unsplit(listing), fmt.Errorf("step %q: %w: %w", req.Step.ID, port.ErrInvalid, err)
	}
	in := pw.Input{Listing: listing, Args: o.Args, Times: req.Times, Count: 1, Level: o.Level, Mode: pw.ModeGrep,
		Reporters: []string{"line"}, Shared: o.Shared, Overhead: o.Overhead, Default: o.Default, Narrowed: len(req.Only) > 0, Output: listing.Output(dir)}
	if supported {
		in.Mode = pw.ModeList
	}
	in.Count = shardCount(req, in)
	merge := port.Merge{Config: listing.Merged(), Files: listing.ReportPaths()}
	if in.Count < 2 || req.Step.Isolate != "" || merge.Config == "" {
		merge = port.Merge{}
	} else {
		in.Reporters = append(in.Reporters, "blob")
	}
	p, err := pw.Build(in)
	if err != nil {
		return planned{}, port.SplitPlan{}, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	out := port.SplitPlan{Balanced: p.Mode != pw.ModeShard, Units: port.Units{All: p.IDs(), Parts: map[string][]string{}}}
	if len(p.Shared) > 0 {
		part := sharedPart
		if p.Mode == pw.ModeShard {
			part = ownPart
		}
		for _, test := range p.Tests {
			if slices.Contains(p.Shared, test.Project) {
				out.Units.Parts[part] = append(out.Units.Parts[part], test.ID)
			}
		}
	}
	prefix := collection(req, listing.Origins)
	if merge.Config != "" {
		prefix += pw.BlobEnv + `="$VTC_RESULTS` + pw.BlobSuffix + `" `
	}
	for _, sh := range p.Shards {
		run, err := shardRun(p, sh, prefix)
		if err != nil {
			return planned{}, port.SplitPlan{}, err
		}
		out.Shards = append(out.Shards, port.Shard{Run: []string{run}, Estimate: sh.Cost, Units: sh.IDs})
	}
	out.Note = noteOf(p)
	if len(p.Shards) > 1 {
		out.Clear, out.Merge = slices.Concat(listing.Outputs(dir), listing.ReportPaths()), merge
	}
	if len(p.Shards) > 1 && merge.Config == "" {
		out.Note = joinNotes(out.Note, listing.ReportNote("a shard would leave its own tests only; vtc report shows this run whole, and vtc run --serial writes it"))
	}
	if len(p.Shards) == 1 {
		alone := unsplit(listing)
		out.Clear, out.Results, out.Note = alone.Clear, alone.Results, joinNotes(out.Note, alone.Note)
	}
	return planned{plan: p, listing: listing}, out, nil
}

func shardCount(req port.SplitRequest, in pw.Input) int {
	switch {
	case req.Step.Split.Shards > 0:
		return req.Step.Split.Shards
	case req.Step.Split.Target > 0:
		one := in
		one.Count = 1
		p, err := pw.Build(one)
		if err != nil || p.Mode == pw.ModeShard || len(p.Shards) == 0 {
			return max(1, req.Fallback)
		}
		n := int((p.Shards[0].Cost + req.Step.Split.Target - 1) / req.Step.Split.Target)
		return min(max(1, n), max(1, len(p.Tests)))
	}
	return max(1, req.Fallback)
}

func noteOf(p pw.Plan) string {
	var notes []string
	if p.Mode == pw.ModeShard {
		notes = append(notes, p.Reason)
	}
	if p.Mode == pw.ModeGrep {
		notes = append(notes, "each shard selects its tests by an anchored --grep (--test-list needs Playwright 1.56 and titles with no blank end)")
	}
	if p.Method != "" {
		notes = append(notes, "partitioned by "+p.Method)
	}
	return strings.Join(slices.Concat(notes, p.Notes), "; ")
}

func collection(req port.SplitRequest, origins []string) string {
	if req.Step.Select == nil || req.Step.Select.By != CoverageName {
		return ""
	}
	script, err := cover.Preload(filepath.Join(req.Root, ".vtc", "playwright-coverage"))
	if err != nil {
		return ""
	}
	return cover.ShellPrefix(script, `"$VTC_RESULTS`+RawSuffix+`"`, origins...) + " "
}

func shardRun(p pw.Plan, sh pw.Shard, prefix string) (string, error) {
	argv, err := p.Command(sh.Index, listSentinel)
	if err != nil {
		return "", err
	}
	if argv == nil {
		return emptyReport, nil
	}
	words := make([]string, len(argv)-1)
	for i, a := range argv[1:] {
		words[i] = quote(a)
		if a == listSentinel {
			words[i] = listVar
		}
	}
	line := resultsEnv + " " + prefix + "npx " + strings.Join(words, " ")
	if p.Mode != pw.ModeList {
		return line, nil
	}
	rows := make([]string, len(sh.Lines))
	for i, l := range sh.Lines {
		rows[i] = quote(l)
	}
	return `l=$(mktemp) || exit 1; printf '%s\n' ` + strings.Join(rows, " ") + ` > "$l"; ` + line + `; s=$?; rm -f "$l"; exit $s`, nil
}

// Plan lists the suite, or only the tests of req.Only, and packs it into Split.Shards shards, or shards of Split.Target time each.
// With no time recorded it hands the split to Playwright's own --shard i/n over Fallback shards and says so in the note.
func (s Splitter) Plan(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	_, out, err := s.plan(ctx, req)
	return out, err
}

// Verify plans like Plan, lists the suite again and fails unless every listed test is in exactly one shard.
func (s Splitter) Verify(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	got, out, err := s.plan(ctx, req)
	if err != nil {
		return port.SplitPlan{}, err
	}
	if got.plan.Mode == pw.ModeShard {
		return out, nil
	}
	ran := make([][]string, len(got.plan.Shards))
	for i, sh := range got.plan.Shards {
		ran[i] = sh.IDs
	}
	if err := pw.CheckRan(got.listing.IDs(), out.Units.Parts[sharedPart], ran); err != nil {
		return out, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	return out, nil
}

// Check fails unless each test of req.Units ran exactly once across the shards, and a shared test ran once in each busy shard.
// A test retried and passed is one test.
func (Splitter) Check(_ context.Context, req port.SplitRequest, ran []port.ShardResults) error {
	if _, err := parse(req.Step); err != nil {
		return err
	}
	shards := make([][]string, len(ran))
	for i, r := range ran {
		for _, t := range r.Tests {
			shards[i] = append(shards[i], t.Name)
		}
	}
	check, shared := pw.CheckRan, req.Units.Parts[sharedPart]
	if own := req.Units.Parts[ownPart]; len(own) > 0 {
		check, shared = pw.CheckOwnShards, own
	}
	if err := check(req.Units.All, shared, shards); err != nil {
		return fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	return nil
}

// Read parses a JSON reporter document: the time of each test that ran, its outcome, and a text of the run in log.
func (Splitter) Read(results io.Reader, log io.Writer) (port.ShardResults, error) {
	data, err := io.ReadAll(results)
	if err != nil {
		return port.ShardResults{}, fmt.Errorf("read test results: %w", err)
	}
	rep, err := pw.ReadReport(bytes.TrimSpace(data))
	if err != nil {
		return port.ShardResults{}, err
	}
	if log == nil {
		log = io.Discard
	}
	out := port.ShardResults{Times: map[string]time.Duration{}}
	for _, r := range rep.Results {
		if r.Outcome != pw.OutcomeSkipped && r.Outcome != pw.OutcomeDidNotRun {
			out.Times[r.ID] = r.Duration
		}
		out.Tests = append(out.Tests, port.TestResult{Name: r.ID, Result: string(r.Outcome), Package: packageOf(r.ID)})
		fmt.Fprintf(log, "%s %s (%s, %d attempt)\n", strings.ToUpper(string(r.Outcome)), r.ID, r.Duration, r.Attempts)
		if !r.Passed() && len(r.Messages) > 0 {
			fmt.Fprintf(log, "%s\n", r.Messages[len(r.Messages)-1])
		}
	}
	for _, e := range rep.Errors {
		fmt.Fprintf(log, "error outside a test: %s\n", e)
	}
	return out, nil
}

func packageOf(id string) string {
	parts := strings.SplitN(id, pw.Sep, 3)
	if len(parts) < 2 {
		return ""
	}
	file, _, _ := strings.Cut(parts[1], ":")
	return file
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

func quote(s string) string {
	if safeWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quoteAll(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = quote(w)
	}
	return out
}

func invalid(step, problem, fix string) error {
	return fmt.Errorf("step %q %s (fix: %s): %w", step, problem, fix, port.ErrInvalid)
}
