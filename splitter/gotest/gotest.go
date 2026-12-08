// Package gotest is the port.Splitter for Go tests: packages and top-level tests packed into shards by recorded time.
package gotest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/gotest"
)

// Name is the name the splitter is registered under: split.by in shinsoku.yml.
const Name = "gotest"

const resultsRedirect = ` > "$SHINSOKU_RESULTS"`

const (
	cutNote     = "tests of a cut package run in separate processes: they must not depend on one another, on shared process state or on one package timeout"
	wrapperNote = "a wrapper command runs unsplit, because shinsoku cannot see which packages and tests the wrapper selects; proving its split (shinsoku verify --prove) is not implemented yet"
	emptyNote   = "no package listed, so it runs unsplit, as the serial run does"
)

const stderrLines = 10

// Splitter implements port.Splitter over the go tool, which it runs through Runner.
type Splitter struct {
	Runner gotest.Runner
}

// CLI runs a command with environ and returns its standard output; a failure carries the last lines of standard error.
type CLI struct {
	Environ []string
}

// Run implements gotest.Runner.
func (c CLI) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, c.Environ
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, lastLines(stderr.String(), stderrLines))
	}
	return out, nil
}

// WithEnv returns a CLI whose environment also holds env, which wins over Environ: the listing sees what the step sees.
func (c CLI) WithEnv(env map[string]string) gotest.Runner {
	out := slices.Clone(c.Environ)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = slices.DeleteFunc(out, func(kv string) bool { return strings.HasPrefix(kv, k+"=") })
		out = append(out, k+"="+env[k])
	}
	return CLI{Environ: out}
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

type envRunner interface {
	WithEnv(env map[string]string) gotest.Runner
}

type options struct {
	packages    []string
	flags       string
	allowCached bool
	cutTests    bool
	template    string
	wrapper     bool
}

// DefaultCommand is the command template of a split step without command: in its split options.
const DefaultCommand = "go test {flags} {packages}"

func parse(step port.Step) (options, error) {
	o, want, err := parseOptions(step)
	if err != nil {
		return options{}, err
	}
	if len(step.Run) != 1 || strings.Join(strings.Fields(step.Run[0]), " ") != want {
		return options{}, invalid(step.ID, "has a run that does not match its split options", fmt.Sprintf("set run: %s, so the unsplit run and the shards test the same packages with the same flags", want))
	}
	return o, nil
}

func parseOptions(step port.Step) (options, string, error) {
	if step.Split == nil {
		return options{}, "", invalid(step.ID, "is not a split step", "add split: to the step")
	}
	o := options{packages: []string{"./..."}, template: DefaultCommand}
	for key, vals := range step.Split.Options {
		switch key {
		case "packages":
			if len(vals) == 0 {
				return options{}, "", invalid(step.ID, "has an empty packages list", `list package patterns, for example packages: ["./..."]`)
			}
			o.packages = vals
		case "flags":
			o.flags = strings.Join(strings.Fields(strings.Join(vals, " ")), " ")
		case "allow-cached", "tests":
			if len(vals) != 1 || (vals[0] != "true" && vals[0] != "false") {
				return options{}, "", invalid(step.ID, fmt.Sprintf("has a %s that is not true or false", key), fmt.Sprintf("set %s: true, or remove it", key))
			}
			if key == "tests" {
				o.cutTests = vals[0] == "true"
			} else {
				o.allowCached = vals[0] == "true"
			}
		case "command":
			if len(vals) != 1 || !strings.Contains(vals[0], "{flags}") || !strings.Contains(vals[0], "{packages}") {
				return options{}, "", invalid(step.ID, "has a command without both {flags} and {packages}", "write a template such as "+DefaultCommand+"; the command must accept -json, -run and -skip where {flags} stands")
			}
			o.template = strings.Join(strings.Fields(vals[0]), " ")
		default:
			return options{}, "", invalid(step.ID, fmt.Sprintf("has the unknown gotest option %q", key), "gotest takes packages, flags, command, tests and allow-cached")
		}
	}
	prefix, wrapper, err := checkTemplate(step.ID, templateFields(o.template), o.cutTests)
	if err != nil {
		return options{}, "", err
	}
	want := command(o.template, o.flags, o.packages)
	if !wrapper {
		o.template, o.flags = DefaultCommand, strings.Join(slices.Concat(prefix, strings.Fields(o.flags)), " ")
	}
	o.wrapper = wrapper
	if err := checkFlags(step.ID, o); err != nil {
		return options{}, "", err
	}
	if err := checkGOFLAGS(step.ID, "GOFLAGS in its env", step.Env["GOFLAGS"], o.cutTests); err != nil {
		return options{}, "", err
	}
	return o, want, nil
}

// Flags returns the go test flags a gotest split step runs with: the words of a go test command template merged in front
// of its flags, in order, so go's last-wins rule holds; it refuses the step as Whole does.
func Flags(step port.Step) (string, error) {
	o, _, err := parseOptions(step)
	if err != nil {
		return "", err
	}
	return o.flags, nil
}

func countOne(flags string) bool {
	s := scan{where: "flags", shell: true}
	return s.fields(strings.Fields(flags)) == nil && s.countOne
}

// Replays reports whether go test may replay the step's results from its cache: allow-cached: true without -count=1.
func (Splitter) Replays(step port.Step) bool {
	o, err := parse(step)
	return err == nil && o.allowCached && !countOne(o.flags)
}

func command(template, flags string, packages []string) string {
	quoted := make([]string, len(packages))
	for i, p := range packages {
		quoted[i] = quote(p)
	}
	out := strings.ReplaceAll(template, "{flags}", flags)
	return strings.Join(strings.Fields(strings.ReplaceAll(out, "{packages}", strings.Join(quoted, " "))), " ")
}

// Whole returns run with -json added where {flags} stands and its stream sent to $SHINSOKU_RESULTS.
// Run must be the split's command template filled with its flags and packages.
func (Splitter) Whole(step port.Step) ([]string, error) {
	o, err := parse(step)
	if err != nil {
		return nil, err
	}
	return whole(o, o.packages), nil
}

func whole(o options, packages []string) []string {
	return []string{command(o.template, strings.TrimSpace("-json "+o.flags), packages) + resultsRedirect}
}

// Plan packs the listed packages, or only req.Only, into shards by recorded time; with none recorded it spreads them over Fallback shards.
// Listing uses the build flags of flags (-tags, -race, -mod…), so it sees the files the shards compile.
func (s Splitter) Plan(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	_, _, out, err := s.plan(ctx, req)
	return out, err
}

// Verify plans like Plan, then lists every package and test again and fails unless each runs in exactly one shard.
func (s Splitter) Verify(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	g, inner, out, err := s.plan(ctx, req)
	if err != nil {
		return port.SplitPlan{}, err
	}
	if out.Whole {
		return out, nil
	}
	if err := g.VerifyPlan(ctx, inner); err != nil {
		return out, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	return out, nil
}

func (s Splitter) runner(flags string, env map[string]string) gotest.Runner {
	r := s.Runner
	if e, ok := r.(envRunner); ok && len(env) > 0 {
		r = e.WithEnv(env)
	}
	return gotest.WithBuildFlags(r, gotest.BuildFlags(flags))
}

// Validate refuses a split step whose effective GOFLAGS, as go env reports it in the project with the step's env and
// split by go's quoting rules, holds a flag a split cannot honour; shinsoku runs it before anything runs, in both modes.
func (s Splitter) Validate(ctx context.Context, req port.SplitRequest) error {
	o, err := parse(req.Step)
	if err != nil {
		return err
	}
	r := s.runner(o.flags, req.Step.Env)
	if r == nil {
		return fmt.Errorf("gotest splitter: %w: nil runner", gotest.ErrInvalidInput)
	}
	out, err := r.Run(ctx, req.Root, "go", "env", "GOFLAGS")
	if err != nil {
		return fmt.Errorf("step %q: read GOFLAGS: %w", req.Step.ID, err)
	}
	return checkGOFLAGS(req.Step.ID, "the effective GOFLAGS", strings.TrimRight(string(out), "\n"), o.cutTests)
}

func (s Splitter) gotest(flags string, env map[string]string) (*gotest.Go, error) {
	g, err := gotest.New(s.runner(flags, env))
	if err != nil {
		return nil, fmt.Errorf("gotest splitter: %w", err)
	}
	return g, nil
}

func (s Splitter) plan(ctx context.Context, req port.SplitRequest) (*gotest.Go, gotest.Plan, port.SplitPlan, error) {
	o, err := parse(req.Step)
	if err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, err
	}
	if err := s.Validate(ctx, req); err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, err
	}
	if o.wrapper {
		return nil, gotest.Plan{}, port.SplitPlan{Shards: []port.Shard{{Run: whole(o, patterns(o, req))}}, Note: wrapperNote, Whole: true}, nil
	}
	g, err := s.gotest(o.flags, req.Step.Env)
	if err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, err
	}
	opts := gotest.Options{CutTests: o.cutTests,
		Dir: filepath.Join(req.Root, req.Step.Dir), Patterns: patterns(o, req), Times: unflatten(req.Times),
		Target: req.Step.Split.Target, Count: req.Step.Split.Shards, Flags: strings.TrimSpace("-json " + o.flags),
		Command: o.template + resultsRedirect,
	}
	pkgs, err := g.ListPackages(ctx, opts.Dir, opts.Patterns)
	if err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	opts.Listed = append([]string{}, pkgs...)
	balanced, unknown := covered(pkgs, opts.Times)
	note := ""
	if !balanced {
		note = "no recorded times yet, so packages are spread evenly by count; the next shinsoku run records them"
		if opts.Target > 0 {
			opts.Target, opts.Count = 0, max(1, req.Fallback)
		}
	}
	inner, err := g.Plan(ctx, opts)
	if err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	if len(inner.Shards) == 0 {
		return g, inner, port.SplitPlan{Shards: []port.Shard{{Run: whole(o, o.packages)}}, Note: emptyNote, Whole: true}, nil
	}
	out := port.SplitPlan{Balanced: balanced, Note: note, Cut: inner.Cut, Units: port.Units{All: inner.Listing.Packages, Parts: inner.Listing.Tests}}
	for _, sh := range inner.Shards {
		out.Shards = append(out.Shards, port.Shard{Run: []string{sh.Command}, Estimate: sh.Cost})
	}
	if balanced && len(unknown) > 0 {
		out.Note = appendNote(out.Note, fmt.Sprintf("%s never measured, so estimated: %s (a package is measured only when its shard passes)", plural(len(unknown), "package"), listed(unknown)))
	}
	for _, n := range inner.Notes {
		out.Note = appendNote(out.Note, n)
	}
	for _, u := range inner.Unsplit {
		out.Note = appendNote(out.Note, fmt.Sprintf("%s %s", u.Package, u.Reason))
	}
	if len(inner.Cut) > 0 {
		out.Note = appendNote(out.Note, cutNote)
	}
	return g, inner, out, nil
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func listed(names []string) string {
	const shown = 5
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}

func patterns(o options, req port.SplitRequest) []string {
	if len(req.Only) > 0 {
		return req.Only
	}
	return o.packages
}

func covered(pkgs []string, times gotest.Times) (bool, []string) {
	if len(times.Packages) == 0 && len(times.Tests) == 0 {
		return false, nil
	}
	var unknown []string
	for _, p := range pkgs {
		if _, ok := times.Packages[p]; !ok && len(times.Tests[p]) == 0 {
			unknown = append(unknown, p)
		}
	}
	return len(unknown) < len(pkgs), unknown
}

type event struct {
	Action      string
	Package     string
	ImportPath  string
	Test        string
	Output      string
	FailedBuild string
}

// Package results: the package passed, failed, failed to build, or had no test files.
const (
	PackagePassed      = "pass"
	PackageFailed      = "fail"
	PackageBuildFailed = "build-failed"
	PackageNoTests     = "no-tests"
)

func packageResult(e event) string {
	switch {
	case e.FailedBuild != "":
		return PackageBuildFailed
	case e.Action == "skip":
		return PackageNoTests
	case e.Action == "fail":
		return PackageFailed
	default:
		return PackagePassed
	}
}

// Check fails unless each package of req.Units, the listing frozen when the step became ready, ran in exactly one
// shard, no shard ran another, and each listed top-level test of a package in req.Cut ran once.
func (Splitter) Check(_ context.Context, req port.SplitRequest, ran []port.ShardResults) error {
	if _, err := parse(req.Step); err != nil {
		return err
	}
	shards := make([]gotest.Ran, len(ran))
	for i, r := range ran {
		shards[i].Tests = map[string][]string{}
		for _, p := range r.Packages {
			shards[i].Packages = append(shards[i].Packages, p.Name)
		}
		for _, t := range r.Tests {
			name := strings.TrimPrefix(t.Name, t.Package+".")
			if t.Package == "" || strings.Contains(name, "/") {
				continue
			}
			shards[i].Tests[t.Package] = append(shards[i].Tests[t.Package], name)
		}
	}
	if err := gotest.CheckRan(gotest.Listing{Packages: req.Units.All, Tests: req.Units.Parts}, shards, req.Cut); err != nil {
		return fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	return nil
}

// Read parses a go test -json stream: unit times, the result of every test and subtest, and the stream as text in log.
func (Splitter) Read(results io.Reader, log io.Writer) (port.ShardResults, error) {
	data, err := io.ReadAll(results)
	if err != nil {
		return port.ShardResults{}, fmt.Errorf("read test results: %w", err)
	}
	times, err := gotest.ReadTimes(bytes.NewReader(data))
	if err != nil {
		return port.ShardResults{}, err
	}
	out := port.ShardResults{Times: flatten(times)}
	if log == nil {
		log = io.Discard
	}
	text := bufio.NewWriter(log)
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var e event
		if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &e) != nil {
			_, _ = text.Write(append(slices.Clone(line), '\n'))
			continue
		}
		switch e.Action {
		case "output", "build-output":
			_, _ = text.WriteString(e.Output)
		case "pass", "fail", "skip":
			if e.Test != "" {
				out.Tests = append(out.Tests, port.TestResult{Name: e.Package + "." + e.Test, Result: e.Action, Package: e.Package})
				continue
			}
			if e.Package != "" {
				out.Packages = append(out.Packages, port.TestResult{Name: e.Package, Result: packageResult(e), Package: e.Package})
			}
		}
	}
	if err := sc.Err(); err != nil {
		return port.ShardResults{}, fmt.Errorf("read test results: %w", err)
	}
	if err := text.Flush(); err != nil {
		return port.ShardResults{}, fmt.Errorf("write test log: %w", err)
	}
	return out, nil
}

func flatten(t gotest.Times) map[string]time.Duration {
	out := make(map[string]time.Duration, len(t.Packages))
	for p, d := range t.Packages {
		out[p] = d
	}
	for p, tests := range t.Tests {
		for name, d := range tests {
			out[p+" "+name] = d
		}
	}
	return out
}

func unflatten(m map[string]time.Duration) gotest.Times {
	t := gotest.Times{Packages: map[string]time.Duration{}, Tests: map[string]map[string]time.Duration{}}
	for key, d := range m {
		pkg, name, isTest := strings.Cut(key, " ")
		if !isTest {
			t.Packages[pkg] = d
			continue
		}
		if t.Tests[pkg] == nil {
			t.Tests[pkg] = map[string]time.Duration{}
		}
		t.Tests[pkg][name] = d
	}
	return t
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

func quote(s string) string {
	if safeWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func appendNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

func invalid(step, problem, fix string) error {
	return fmt.Errorf("step %q %s (fix: %s): %w", step, problem, fix, port.ErrInvalid)
}
