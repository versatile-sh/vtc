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
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
)

// Name is the name the splitter is registered under: split.by in vtc.yml.
const Name = "gotest"

// ResultsRedirect ends the command of a shard: its standard output goes to the file VTC_RESULTS names.
const ResultsRedirect = ` > "$VTC_RESULTS"`

const (
	cutNote        = "tests of a cut package run in separate processes: they must not depend on one another, on shared process state or on one package timeout"
	wrapperNote    = "a wrapper command runs unsplit, because vtc cannot see which packages and tests the wrapper selects; proving its split (vtc verify --prove) is not implemented yet"
	unsplitNote    = "runs unsplit as one go test, with go's own parallelism, because "
	overlapNote    = "overlap does nothing here, because only the vxtest engine, without binaries: reuse, runs waiting packages beside the others"
	cutInsideNote  = "with tests: true the engine may cut the one package that holds up the run into processes, once it has passed in one process as it is now"
	emptyNote      = "no package listed, so it runs unsplit, as the serial run does"
	oneMachineNote = "its %d shards would share this machine, %d at a time, each go test compiling the shared packages again; go's own -p already runs as many packages as there are CPUs"
)

const stderrLines = 10

// Splitter implements port.Splitter over the go tool, which it runs through Runner.
type Splitter struct {
	Runner gotest.Runner
	Self   string
	Vxtest func() bool
}

// CLI runs a command with environ and PWD set to its directory, and returns its standard output; a failure carries the
// last lines of standard error.
type CLI struct {
	Environ []string
}

// Run implements gotest.Runner.
func (c CLI) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, c.Environ
	if abs, err := filepath.Abs(dir); err == nil {
		cmd.Env = append(slices.DeleteFunc(slices.Clone(c.Environ), func(kv string) bool { return strings.HasPrefix(kv, "PWD=") }), "PWD="+abs)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := trace.Output(ctx, cmd)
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

func (o options) refusesTimeout() bool { return o.cutTests && !o.processTime }

type options struct {
	packages      []string
	flags         string
	cutTests      bool
	processTime   bool
	template      string
	wrapper       bool
	min           *time.Duration
	overhead      time.Duration
	reuse         bool
	build         bool
	engine        string
	shardsLocally bool
	overlap       bool
	debug         bool
	cutInside     bool
	modules       []string
	rules         []Rule
}

// EngineWord is the first go-test word of a shard run through the vxtest engine; ReuseWord follows it with binaries: reuse,
// OverlapWord with overlap: true, CutWord with tests: true on one machine, StateWord with the folder vtc keeps its records in, which the engine is told apart from the project, and
// BuiltWord with a file to make once the first test binary of the command is built and started, or nothing more will be built.
const (
	EngineWord  = "-engine=vxtest"
	ReuseWord   = "-binaries=reuse"
	OverlapWord = "-overlap"
	DebugWord   = "-debug"
	CutWord     = "-cut"
	StateWord   = "-state="
	BuiltWord   = "-built="
)

// WaySuffix ends the name of the file beside the results in which the engine says which packages it cut.
const WaySuffix = ".way"

// BinariesBuild is the binaries option that makes vtc plan build the test binaries of the plan, as plan --build does.
const BinariesBuild = "build"

// DefaultCommand is the command template of a split step without command: in its split options.
const DefaultCommand = "go test {flags} {packages}"

func parse(step port.Step) (options, error) {
	o, want, err := parseOptions(step)
	if err != nil {
		return options{}, err
	}
	if len(o.modules) == 0 && (len(step.Run) != 1 || strings.Join(strings.Fields(step.Run[0]), " ") != want) {
		return options{}, invalid(step.ID, "has a run that does not match its split options", fmt.Sprintf("set run: %s, so the unsplit run and the shards test the same packages with the same flags", want))
	}
	return o, nil
}

func parseOptions(step port.Step) (options, string, error) {
	if step.Split == nil {
		return options{}, "", invalid(step.ID, "is not a split step", "add split: to the step")
	}
	o := options{packages: []string{"./..."}, template: DefaultCommand}
	var flagRules, envRules []string
	for key, vals := range step.Split.Options {
		switch key {
		case "packages":
			if len(vals) == 0 {
				return options{}, "", invalid(step.ID, "has an empty packages list", `list package patterns, for example packages: ["./..."]`)
			}
			o.packages = vals
		case "flags":
			o.flags = strings.Join(strings.Fields(strings.Join(vals, " ")), " ")
		case "allow-cached", "tests", "subtests", "overlap", "debug":
			if len(vals) != 1 || (vals[0] != "true" && vals[0] != "false") {
				return options{}, "", invalid(step.ID, fmt.Sprintf("has a %s that is not true or false", key), fmt.Sprintf("set %s: true, or remove it", key))
			}
			switch key {
			case "tests":
				o.cutTests = vals[0] == "true"
			case "overlap":
				o.overlap = vals[0] == "true"
			case "debug":
				o.debug = vals[0] == "true"
			}
		case "nocut":
			for _, pat := range vals {
				if _, err := path.Match(pat, ""); err != nil || pat == "" {
					return options{}, "", invalid(step.ID, fmt.Sprintf("has a nocut pattern %q that is not valid", pat), "list test names or \"<package> <Test>\" patterns, for example nocut: [TestCompareAll, \"example.com/m/pkg TestBig\"]")
				}
			}
		case "timeout-scope":
			if len(vals) != 1 || vals[0] != "process" {
				return options{}, "", invalid(step.ID, "has a timeout-scope that is not process", "set timeout-scope: process, which says -timeout bounds each process of a package cut by test, or remove it")
			}
			o.processTime = true
		case "min":
			d, err := time.ParseDuration(strings.Join(vals, ""))
			if len(vals) != 1 || err != nil || d < 0 {
				return options{}, "", invalid(step.ID, "has a min that is not a duration", "set min: 30s, the recorded total under which the step runs unsplit, or 0s to always split by target")
			}
			o.min = &d
		case "overhead":
			d, err := time.ParseDuration(strings.Join(vals, ""))
			if len(vals) != 1 || err != nil || d <= 0 {
				return options{}, "", invalid(step.ID, "has an overhead that is not a positive duration", "set overhead: 300ms, the cost of one more go test package invocation in a shard, or remove it")
			}
			o.overhead = d
		case "binaries":
			if len(vals) != 1 || (vals[0] != "reuse" && vals[0] != "link" && vals[0] != BinariesBuild) {
				return options{}, "", invalid(step.ID, "has binaries that is not reuse, link or build", "set binaries: reuse to keep each package's test binary between runs, binaries: build to build them once at plan time, or remove it")
			}
			o.reuse = vals[0] == "reuse"
			o.build = vals[0] == BinariesBuild
		case "engine":
			if len(vals) != 1 || (vals[0] != "go" && vals[0] != "vxtest") {
				return options{}, "", invalid(step.ID, "has an engine that is not go or vxtest", "set engine: go to always run go test, or remove it")
			}
			o.engine = vals[0]
		case "local":
			if len(vals) != 1 || (vals[0] != "one" && vals[0] != "shards") {
				return options{}, "", invalid(step.ID, "has a local that is not one or shards", "set local: shards to keep the shards on one machine, or remove it")
			}
			o.shardsLocally = vals[0] == "shards"
		case "command":
			if len(vals) != 1 || !strings.Contains(vals[0], "{flags}") || !strings.Contains(vals[0], "{packages}") {
				return options{}, "", invalid(step.ID, "has a command without both {flags} and {packages}", "write a template such as "+DefaultCommand+"; the command must accept -json, -run and -skip where {flags} stands")
			}
			o.template = strings.Join(strings.Fields(vals[0]), " ")
		case "modules":
			mods, err := parseModules(step.ID, vals)
			if err != nil {
				return options{}, "", err
			}
			o.modules = mods
		case "package-flags":
			flagRules = vals
		case "package-env":
			envRules = vals
		default:
			return options{}, "", invalid(step.ID, fmt.Sprintf("has the unknown gotest option %q", key), "gotest takes packages, flags, command, tests, subtests, nocut, min, overhead, binaries, local, overlap, engine, timeout-scope, allow-cached, modules, package-flags and package-env")
		}
	}
	if o.processTime && !o.cutTests {
		return options{}, "", invalid(step.ID, "has timeout-scope: process without tests: true, so no package is cut into processes", "add tests: true, or remove timeout-scope")
	}
	rules, err := parseRules(step.ID, o, flagRules, envRules)
	if err != nil {
		return options{}, "", err
	}
	o.rules = rules
	prefix, wrapper, err := checkTemplate(step.ID, templateFields(o.template), o.refusesTimeout())
	if err != nil {
		return options{}, "", err
	}
	want := command(o.template, o.flags, o.packages)
	if !wrapper {
		o.template, o.flags = DefaultCommand, strings.Join(slices.Concat(prefix, strings.Fields(o.flags)), " ")
	}
	o.wrapper = wrapper
	if o.reuse && wrapper {
		return options{}, "", invalid(step.ID, "has binaries: reuse with a wrapper command", "remove binaries: reuse, or run go test directly")
	}
	if o.engine == "vxtest" && wrapper {
		return options{}, "", invalid(step.ID, "has engine: vxtest with a wrapper command", "remove engine: vxtest, or run go test directly")
	}
	if o.overlap && (wrapper || o.engine == "go" || o.reuse || o.build) {
		return options{}, "", invalid(step.ID, "has overlap: true on a step the vxtest engine does not run", "remove overlap, or remove the wrapper command, engine: go and binaries")
	}
	if o.debug && (wrapper || o.engine == "go" || o.reuse || o.build) {
		return options{}, "", invalid(step.ID, "has debug: true on a step the vxtest engine does not run", "remove debug, or remove the wrapper command, engine: go and binaries")
	}
	if err := checkFlags(step.ID, o); err != nil {
		return options{}, "", err
	}
	if err := checkGOFLAGS(step.ID, "GOFLAGS in its env", step.Env["GOFLAGS"], o.refusesTimeout()); err != nil {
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

// Replays reports whether go test may replay the step's results from its cache: its flags do not end on -count=1.
func (Splitter) Replays(step port.Step) bool {
	o, err := parse(step)
	return err == nil && !countOne(o.flags)
}

// Fresh returns step with -count=1 added last to its flags and to its run, so go test bypasses its cache; a step it cannot
// change safely (a wrapper command, flags it refuses) comes back as it was.
func (Splitter) Fresh(step port.Step) port.Step {
	o, _, err := parseOptions(step)
	if err != nil || o.wrapper || countOne(o.flags) {
		return step
	}
	opts := maps.Clone(step.Split.Options)
	if opts == nil {
		opts = map[string][]string{}
	}
	flags := strings.Fields(strings.Join(opts["flags"], " "))
	opts["flags"] = []string{strings.Join(append(flags, "-count=1"), " ")}
	template := DefaultCommand
	if v := opts["command"]; len(v) == 1 {
		template = strings.Join(strings.Fields(v[0]), " ")
	}
	split := *step.Split
	split.Options = opts
	step.Split = &split
	step.Run = []string{command(template, opts["flags"][0], o.packages)}
	return step
}

func command(template, flags string, packages []string) string {
	quoted := make([]string, len(packages))
	for i, p := range packages {
		quoted[i] = quote(p)
	}
	out := strings.ReplaceAll(template, "{flags}", flags)
	return strings.Join(strings.Fields(strings.ReplaceAll(out, "{packages}", strings.Join(quoted, " "))), " ")
}

// Whole returns run with -json added where {flags} stands and its stream sent to $VTC_RESULTS.
// Run must be the split's command template filled with its flags and packages.
func (Splitter) Whole(step port.Step) ([]string, error) {
	o, err := parse(step)
	if err != nil {
		return nil, err
	}
	return whole(o, o.packages), nil
}

func whole(o options, packages []string) []string {
	return []string{command(o.template, strings.TrimSpace("-json "+o.flags), packages) + ResultsRedirect}
}

// Plan packs the listed packages, or only req.Only, into shards by recorded time, or into one go test, longest first, when shards
// would share one machine (req.OneMachine), unless a cut package's shards all run at once; req.OnlyTests anchors -run per package.
func (s Splitter) Plan(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	_, _, out, err := s.plan(ctx, req, true)
	return out, err
}

// Prefetch lists the packages Plan will list for req and drops the answer: a runner that remembers the call hands it to Plan, so the listing overlaps what runs before it.
func (s Splitter) Prefetch(ctx context.Context, req port.SplitRequest) {
	o, err := parse(req.Step)
	if err != nil || o.wrapper {
		return
	}
	g, err := s.gotest(o.flags, req.Step.Env)
	if err != nil {
		return
	}
	_, _ = packagesOf(ctx, g, filepath.Join(req.Root, req.Step.Dir), nil, patterns(o, req))
}

// Verify plans like Plan, then lists every package and test again and fails unless each runs in exactly one shard.
func (s Splitter) Verify(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	g, inner, out, err := s.plan(ctx, req, false)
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
// split by go's quoting rules, holds a flag a split cannot honour; vtc runs it before anything runs, in both modes.
func (s Splitter) Validate(ctx context.Context, req port.SplitRequest) error {
	_, err := s.goflags(ctx, req)
	return err
}

func (s Splitter) goflags(ctx context.Context, req port.SplitRequest) (string, error) {
	o, err := parse(req.Step)
	if err != nil {
		return "", err
	}
	r := s.runner(o.flags, req.Step.Env)
	if r == nil {
		return "", fmt.Errorf("gotest splitter: %w: nil runner", gotest.ErrInvalidInput)
	}
	out, err := r.Run(ctx, req.Root, "go", "env", "GOFLAGS")
	if err != nil {
		return "", fmt.Errorf("step %q: read GOFLAGS: %w", req.Step.ID, err)
	}
	goflags := strings.TrimRight(string(out), "\n")
	return goflags, checkGOFLAGS(req.Step.ID, "the effective GOFLAGS", goflags, o.refusesTimeout())
}

func overlay(flags, goflags string) string {
	fields, _ := gotest.SplitQuoted(goflags)
	path := lastValue(fields, "overlay")
	if p := lastValue(strings.Fields(flags), "overlay"); p != "" {
		path = p
	}
	return path
}

func lastValue(fields []string, name string) string {
	value := ""
	for i, f := range fields {
		if !isFlag(f) {
			continue
		}
		n, v, hasValue := flagName(f)
		switch {
		case n != name:
		case hasValue:
			value = v
		case i+1 < len(fields):
			value = fields[i+1]
		}
	}
	return value
}

func (s Splitter) gotest(flags string, env map[string]string) (*gotest.Go, error) {
	g, err := gotest.New(s.runner(flags, env))
	if err != nil {
		return nil, fmt.Errorf("gotest splitter: %w", err)
	}
	return g, nil
}

func (s Splitter) plan(ctx context.Context, req port.SplitRequest, local bool) (*gotest.Go, gotest.Plan, port.SplitPlan, error) {
	o, err := parse(req.Step)
	if err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, err
	}
	goflags, err := s.goflags(ctx, req)
	if err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, err
	}
	if o.wrapper {
		return nil, gotest.Plan{}, port.SplitPlan{Shards: []port.Shard{{Run: whole(o, patterns(o, req))}}, Note: wrapperNote, Whole: true}, nil
	}
	if len(o.modules) > 0 {
		return nil, gotest.Plan{}, port.SplitPlan{Shards: []port.Shard{{Run: slices.Clone(req.Step.Run)}}, Note: modulesNote, Whole: true}, nil
	}
	o.overlap = local && (o.overlap || req.Overlap)
	o.debug = o.debug || req.Debug
	o.cutInside = local && req.OneMachine && !o.shardsLocally && o.cutTests && !o.reuse
	run := s.shardCommand(o)
	if run != "" {
		o.template = strings.Replace(o.template, "go test", run, 1)
	}
	if o.cutInside = strings.HasSuffix(run, " "+CutWord); o.cutInside {
		o.cutTests = false
	}
	g, err := s.gotest(o.flags, req.Step.Env)
	if err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, err
	}
	g = g.WithOverlay(overlay(o.flags, goflags))
	opts := gotest.Options{CutTests: o.cutTests,
		Dir: filepath.Join(req.Root, req.Step.Dir), Patterns: patterns(o, req), Times: unflatten(req.Times),
		Target: req.Step.Split.Target, Count: req.Step.Split.Shards, Flags: strings.TrimSpace("-json " + o.flags),
		Command: o.template + ResultsRedirect, Overhead: o.overhead, Previous: req.Previous,
	}
	if opts.Overhead == 0 {
		opts.Overhead = req.Overhead
	}
	pkgs, err := packagesOf(ctx, g, opts.Dir, req.Only, opts.Patterns)
	if err != nil {
		return nil, gotest.Plan{}, port.SplitPlan{}, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	var inner gotest.Plan
	var out port.SplitPlan
	for _, gr := range testGroups(pkgs, req.OnlyTests) {
		o2, opts2 := o, opts
		opts2.Listed = append([]string(nil), gr.pkgs...)
		if gr.pattern != "" {
			o2.cutTests = false
			o2.flags = strings.TrimSpace(o.flags + " -run " + quote(gr.pattern))
			opts2.CutTests = false
			opts2.Flags = strings.TrimSpace("-json " + o2.flags)
			opts2.Command = o2.template + ResultsRedirect
		}
		partInner, partOut, err := s.planPackages(ctx, g, o2, req, opts2, local)
		if err != nil {
			return nil, gotest.Plan{}, port.SplitPlan{}, err
		}
		inner = mergeInner(inner, partInner)
		out = mergePlans(out, partOut)
	}
	if o.overlap && !strings.Contains(o.template, " "+OverlapWord) {
		out.Note = appendNote(out.Note, overlapNote)
	}
	if o.cutInside {
		out.Note = appendNote(out.Note, cutInsideNote)
	}
	if len(req.OnlyTests) > 0 {
		if out.Units.Parts == nil {
			out.Units.Parts = map[string][]string{}
		}
		for _, pkg := range slices.Sorted(maps.Keys(req.OnlyTests)) {
			if slices.Contains(out.Units.All, pkg) && !slices.Contains(out.Cut, pkg) {
				out.Units.Parts[pkg] = append([]string(nil), req.OnlyTests[pkg]...)
			}
		}
	}
	return g, inner, out, nil
}

func (s Splitter) planPackages(ctx context.Context, g *gotest.Go, o options, req port.SplitRequest, opts gotest.Options, local bool) (gotest.Plan, port.SplitPlan, error) {
	pkgs := opts.Listed
	balanced, unknown := covered(pkgs, opts.Times)
	note := ""
	if !balanced {
		note = "no recorded times yet, so packages are spread evenly by count; times are recorded only from packages that really run, never from a (cached) replay, so one run with -count=1 records them all"
		if opts.Target > 0 {
			opts.Target, opts.Count = 0, max(1, req.Fallback)
		}
	}
	measured := ""
	if balanced && len(unknown) > 0 {
		measured = fmt.Sprintf("%s never measured, so estimated: %s (a package is measured only when its shard passes)", plural(len(unknown), "package"), listed(unknown))
	}
	if opts.Count > 1 && len(pkgs) > 1 && req.Step.Split.Shards > 0 {
		if why := underMinimum(o, req, pkgs, opts.Times, unknown, balanced); why != "" {
			one, out := unsplit(o, gotest.Plan{Dir: opts.Dir, Patterns: slices.Clone(opts.Patterns)}, pkgs, opts.Times, appendNote(unsplitNote+why, measured))
			return one, out, nil
		}
	}
	together := local && req.OneMachine && !o.shardsLocally
	opts.Merges = together
	inner, err := g.Plan(ctx, opts)
	if err != nil {
		return gotest.Plan{}, port.SplitPlan{}, fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	if len(inner.Shards) == 0 {
		return inner, port.SplitPlan{Shards: []port.Shard{{Run: whole(o, o.packages)}}, Note: emptyNote, Whole: true}, nil
	}
	if why := cannotPay(o, req, inner, pkgs, opts.Times, unknown, balanced); why != "" {
		one, out := unsplit(o, inner, pkgs, opts.Times, appendNote(unsplitNote+why, measured))
		return one, out, nil
	}
	out := port.SplitPlan{Balanced: balanced, Note: note, Cut: inner.Cut, Units: port.Units{All: inner.Listing.Packages, Parts: inner.Listing.Tests}}
	out.Shards, out.Layout = shards(inner), inner.Layout()
	waves := req.Fallback > 0 && len(out.Shards) > req.Fallback
	if together && len(out.Shards) > 1 && (len(inner.Cut) == 0 || waves) {
		side := min(len(out.Shards), max(1, req.Fallback))
		why := fmt.Sprintf(oneMachineNote, len(out.Shards), side)
		if !req.WarmBuild {
			o.flags = strings.TrimSpace(fmt.Sprintf("-p=%d %s", side*runtime.GOMAXPROCS(0), o.flags))
			why += "; the build cache is cold, so -p is that count times GOMAXPROCS and tests that wait leave their CPUs to others"
		}
		one, whole := unsplit(o, inner, pkgs, opts.Times, appendNote("runs unsplit as one go test, longest packages first, because "+why, measured))
		return one, whole, nil
	}
	out.Note = appendNote(out.Note, measured)
	for _, n := range inner.Notes {
		out.Note = appendNote(out.Note, n)
	}
	for _, u := range inner.Unsplit {
		out.Note = appendNote(out.Note, fmt.Sprintf("%s %s", u.Package, u.Reason))
	}
	if len(inner.Cut) > 0 {
		out.Note = appendNote(out.Note, cutNote)
	}
	return inner, out, nil
}

type testGroup struct {
	pattern string
	pkgs    []string
}

func testGroups(pkgs []string, only map[string][]string) []testGroup {
	if len(pkgs) == 0 || len(only) == 0 {
		return []testGroup{{pkgs: append([]string(nil), pkgs...)}}
	}
	var order []string
	by := map[string][]string{}
	for _, p := range pkgs {
		pattern := ""
		if tests, ok := only[p]; ok {
			pattern = "^$"
			if len(tests) > 0 {
				names := append([]string(nil), tests...)
				slices.Sort(names)
				pattern = gotest.RunPattern(names)
			}
		}
		if _, seen := by[pattern]; !seen {
			order = append(order, pattern)
		}
		by[pattern] = append(by[pattern], p)
	}
	out := make([]testGroup, len(order))
	for i, pattern := range order {
		out[i] = testGroup{pattern: pattern, pkgs: by[pattern]}
	}
	return out
}

func mergeInner(dst, src gotest.Plan) gotest.Plan {
	if len(dst.Shards) == 0 && len(dst.Listing.Packages) == 0 && dst.Dir == "" {
		dst = src
		dst.Shards = append([]gotest.Shard(nil), src.Shards...)
		dst.Listing.Packages = append([]string(nil), src.Listing.Packages...)
		dst.Listing.Tests = maps.Clone(src.Listing.Tests)
		dst.Cut = append([]string(nil), src.Cut...)
		dst.Notes = append([]string(nil), src.Notes...)
		dst.Unsplit = append([]gotest.Unsplit(nil), src.Unsplit...)
		return dst
	}
	if dst.Dir == "" {
		dst.Dir = src.Dir
	}
	dst.Shards = append(dst.Shards, src.Shards...)
	dst.Listing.Packages = append(dst.Listing.Packages, src.Listing.Packages...)
	if dst.Listing.Tests == nil {
		dst.Listing.Tests = map[string][]string{}
	}
	for pkg, tests := range src.Listing.Tests {
		dst.Listing.Tests[pkg] = tests
	}
	dst.Cut = append(dst.Cut, src.Cut...)
	dst.Notes = append(dst.Notes, src.Notes...)
	dst.Unsplit = append(dst.Unsplit, src.Unsplit...)
	return dst
}

func mergePlans(dst, src port.SplitPlan) port.SplitPlan {
	if len(dst.Shards) == 0 && len(dst.Units.All) == 0 && dst.Note == "" {
		return src
	}
	dst.Shards = append(dst.Shards, src.Shards...)
	dst.Balanced = dst.Balanced && src.Balanced
	dst.Note = appendUnique(dst.Note, src.Note)
	dst.Cut = append(dst.Cut, src.Cut...)
	dst.Units.All = append(dst.Units.All, src.Units.All...)
	if dst.Units.Parts == nil {
		dst.Units.Parts = map[string][]string{}
	}
	for pkg, tests := range src.Units.Parts {
		dst.Units.Parts[pkg] = tests
	}
	dst.Whole = dst.Whole && src.Whole
	return dst
}

func appendUnique(note, add string) string {
	if add == "" || note == add || strings.Contains(note, add) {
		return note
	}
	return appendNote(note, add)
}

const minFactor = 2

const explicitShardFloor = time.Second

func cannotPay(o options, req port.SplitRequest, inner gotest.Plan, pkgs []string, times gotest.Times, unknown []string, balanced bool) string {
	if len(inner.Shards) == 1 || inner.Bins == 1 {
		return "the plan has one shard"
	}
	if why := underMinimum(o, req, pkgs, times, unknown, balanced); why != "" {
		return why
	}
	if o.min == nil && req.Step.Split.Shards == 0 && req.Step.Split.Target > 0 && len(inner.Cut) == 0 && req.Fallback > 0 && len(pkgs) <= req.Fallback {
		return fmt.Sprintf("%s, no more than the %d jobs, and go test already runs them side by side", plural(len(pkgs), "package"), req.Fallback)
	}
	return ""
}

func underMinimum(o options, req port.SplitRequest, pkgs []string, times gotest.Times, unknown []string, balanced bool) string {
	limit := minFactor * req.Step.Split.Target
	switch {
	case req.Step.Split.Shards > 0 && (o.min != nil || o.overhead > 0):
		return ""
	case req.Step.Split.Shards > 0:
		limit = time.Duration(req.Step.Split.Shards) * explicitShardFloor
	case o.min != nil:
		limit = *o.min
	}
	if total := recorded(pkgs, times); balanced && len(unknown) == 0 && total < limit {
		return fmt.Sprintf("its recorded total %s is under the %s a split needs to pay (min)", total.Round(time.Millisecond), limit)
	}
	return ""
}

func shards(inner gotest.Plan) []port.Shard {
	if inner.Bins == 0 {
		out := make([]port.Shard, 0, len(inner.Shards))
		for _, sh := range inner.Shards {
			out = append(out, port.Shard{Run: []string{sh.Command}, Estimate: sh.Cost, Units: units(sh)})
		}
		return out
	}
	out := make([]port.Shard, inner.Bins)
	cmds := make([][]string, inner.Bins)
	for _, sh := range inner.Shards {
		cmds[sh.Bin] = append(cmds[sh.Bin], sh.Command)
		out[sh.Bin].Estimate += sh.Cost
		out[sh.Bin].Units = append(out[sh.Bin].Units, units(sh)...)
	}
	kept := out[:0]
	for i := range out {
		if len(cmds[i]) == 0 {
			continue
		}
		out[i].Run = []string{gotest.Commands(cmds[i], ResultsRedirect)}
		out[i].Units = slices.Compact(slices.Sorted(slices.Values(out[i].Units)))
		kept = append(kept, out[i])
	}
	return kept
}

func recorded(pkgs []string, times gotest.Times) time.Duration {
	var total time.Duration
	for _, p := range pkgs {
		if d, ok := times.Packages[p]; ok {
			total += d
			continue
		}
		for _, d := range times.Tests[p] {
			total += d
		}
	}
	return total
}

func unsplit(o options, inner gotest.Plan, pkgs []string, times gotest.Times, note string) (gotest.Plan, port.SplitPlan) {
	pkgs = gotest.LongestFirst(pkgs, times)
	run := command(o.template, strings.TrimSpace("-json "+o.flags), pkgs) + ResultsRedirect
	cost := recorded(pkgs, times)
	one := gotest.Plan{Dir: inner.Dir, Patterns: inner.Patterns, Listing: gotest.Listing{Packages: pkgs, Tests: map[string][]string{}},
		Shards: []gotest.Shard{{Packages: pkgs, Cost: cost, Command: run}}}
	out := port.SplitPlan{Shards: []port.Shard{{Run: []string{run}, Estimate: cost, Units: units(one.Shards[0])}}, Balanced: true, Note: note,
		Units: port.Units{All: pkgs, Parts: map[string][]string{}}}
	return one, out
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

func packagesOf(ctx context.Context, g *gotest.Go, dir string, only, patterns []string) ([]string, error) {
	if len(only) == 0 {
		return g.ListPackages(ctx, dir, patterns)
	}
	out := make([]string, 0, len(only))
	for _, p := range only {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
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
	Elapsed     json.RawMessage
	FailedBuild string
}

func (e event) times() (gotest.Event, bool) {
	out := gotest.Event{Action: e.Action, Package: e.Package, Test: e.Test, Output: e.Output, FailedBuild: e.FailedBuild}
	if len(e.Elapsed) == 0 || string(e.Elapsed) == "null" {
		return out, true
	}
	f, err := strconv.ParseFloat(string(e.Elapsed), 64)
	if err != nil {
		return gotest.Event{}, false
	}
	out.Elapsed = &f
	return out, true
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
// shard, no shard ran another, and each listed test of a cut package, or of req.OnlyTests, ran once.
func (s Splitter) Check(ctx context.Context, req port.SplitRequest, ran []port.ShardResults) error {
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
	listing := gotest.Listing{Packages: req.Units.All, Tests: maps.Clone(req.Units.Parts)}
	if listing.Tests == nil {
		listing.Tests = map[string][]string{}
	}
	for _, pkg := range slices.Sorted(maps.Keys(req.OnlyTests)) {
		if !slices.Contains(listing.Packages, pkg) || slices.Contains(req.Cut, pkg) {
			continue
		}
		listing.Tests[pkg] = append([]string(nil), req.OnlyTests[pkg]...)
		listing.Narrowed = append(listing.Narrowed, pkg)
	}
	cut, err := s.listCut(ctx, req, ran, listing.Tests)
	if err != nil {
		return err
	}
	if err := gotest.CheckRan(listing, shards, append(cut, req.Cut...)); err != nil {
		return fmt.Errorf("step %q: %w", req.Step.ID, err)
	}
	return nil
}

// listCut adds to tests those of each package the engine cut, as its sources declare them, and returns these packages. A package of which
// a test file changed since the tests began is left out: what ran cannot be held against the tests of now.
func (s Splitter) listCut(ctx context.Context, req port.SplitRequest, ran []port.ShardResults, tests map[string][]string) ([]string, error) {
	var cut []string
	var began time.Time
	for _, r := range ran {
		if r.Way == nil {
			continue
		}
		if began.IsZero() || r.Way.Began.Before(began) {
			began = r.Way.Began
		}
		for _, c := range r.Way.Cut {
			cut = append(cut, c.Name)
		}
	}
	if len(cut) == 0 {
		return nil, nil
	}
	o, err := parse(req.Step)
	if err != nil {
		return nil, err
	}
	goflags, err := s.goflags(ctx, req)
	if err != nil {
		return nil, err
	}
	g, err := s.gotest(o.flags, req.Step.Env)
	if err != nil {
		return nil, err
	}
	found, err := g.WithOverlay(overlay(o.flags, goflags)).DeclaredTests(ctx, filepath.Join(req.Root, req.Step.Dir), cut, began)
	if err != nil {
		return nil, fmt.Errorf("step %q: the engine cut %s by test, and whether each test ran once cannot be told: %w", req.Step.ID, strings.Join(cut, ", "), err)
	}
	maps.Copy(tests, found)
	return slices.Collect(maps.Keys(found)), nil
}

// ReadWay reads what the engine wrote beside results about the packages it cut, nil when it cut none.
func ReadWay(results string) *port.Way {
	name := filepath.Clean(results + WaySuffix)
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil
	}
	info, err := os.Stat(name)
	var w struct {
		Schema   string  `json:"schema"`
		Plain    float64 `json:"plain_seconds"`
		Expected float64 `json:"expected_seconds"`
		Took     float64 `json:"took_seconds"`
		Split    []struct {
			Package   string  `json:"package"`
			Processes int     `json:"processes"`
			Seconds   float64 `json:"recorded_seconds"`
		} `json:"split"`
	}
	if err != nil || json.Unmarshal(raw, &w) != nil || w.Schema != "vxtest.split/1" || len(w.Split) == 0 {
		return nil
	}
	seconds := func(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
	out := &port.Way{Plain: seconds(w.Plain), Expected: seconds(w.Expected), Took: seconds(w.Took), Began: info.ModTime().Add(-seconds(w.Took))}
	for _, p := range w.Split {
		out.Cut = append(out.Cut, port.CutPackage{Name: p.Package, Processes: p.Processes, Recorded: seconds(p.Seconds)})
	}
	return out
}

// Read parses a go test -json stream: unit times, the result of every test and subtest, and the stream as text in log.
func (Splitter) Read(results io.Reader, log io.Writer) (port.ShardResults, error) {
	var out port.ShardResults
	if log == nil {
		log = io.Discard
	}
	text := bufio.NewWriter(log)
	times := gotest.NewTimesReader()
	sc := bufio.NewScanner(results)
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	cached := map[string]bool{}
	events := newEventDecoder()
	flaky := map[string]bool{}
	for sc.Scan() {
		line := sc.Bytes()
		var e event
		ok := len(line) > 0 && line[0] == '{'
		if ok {
			e, ok = events.parse(line)
		}
		if !ok {
			times.Line(line)
			_, _ = text.Write(line)
			_ = text.WriteByte('\n')
			continue
		}
		if te, ok := e.times(); ok {
			times.Event(te)
		} else {
			times.Line(line)
		}
		switch e.Action {
		case "output", "build-output":
			_, _ = text.WriteString(e.Output)
			if e.Test != "" {
				break
			}
			if name, how, ok := flakyTest(e.Output); ok {
				if name = e.Package + "." + name; strings.HasSuffix(name, "."+flakyWhole) {
					name = e.Package
				}
				if flaky[name] {
					break
				}
				flaky[name] = true
				out.Flaky = append(out.Flaky, port.TestResult{Name: name, Result: how, Package: e.Package})
			}
			if f := strings.Fields(e.Output); len(f) == 3 && (f[0] == "ok" || f[0] == "FAIL") && f[2] == "(cached)" {
				cached[f[1]] = true
			}
		case "pass", "fail", "skip":
			if e.Test != "" {
				out.Tests = append(out.Tests, port.TestResult{Name: e.Package + "." + e.Test, Result: e.Action, Package: e.Package})
				continue
			}
			if e.Package != "" {
				out.Packages = append(out.Packages, port.TestResult{Name: e.Package, Result: packageResult(e), Package: e.Package, Cached: cached[e.Package]})
			}
		}
	}
	if err := sc.Err(); err != nil {
		return port.ShardResults{}, fmt.Errorf("read test results: %w", err)
	}
	if err := text.Flush(); err != nil {
		return port.ShardResults{}, fmt.Errorf("write test log: %w", err)
	}
	out.Times = flatten(times.Times())
	return out, nil
}

// flakyWhole stands for the test when the engine cannot tell which one failed.
const (
	flakyStart = "vxtest: flaky: "
	flakyWhole = "the package"
)

// flakyHow is how the engine says a test failed and then passed, and how vtc does.
var flakyHow = map[string]string{
	" failed beside waiting packages and passed without them\n": "failed beside waiting packages and passed when its package ran again without them",
	" failed with its package split and passed with it whole\n": "failed with its package cut into processes and passed when it ran again whole; it is not cut again",
}

func flakyTest(line string) (name, how string, ok bool) {
	rest, ok := strings.CutPrefix(line, flakyStart)
	if !ok {
		return "", "", false
	}
	for end, how := range flakyHow {
		if name, ok := strings.CutSuffix(rest, end); ok {
			return name, how, true
		}
	}
	return "", "", false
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

func (s Splitter) shardCommand(o options) string {
	vxtest := o.engine == "vxtest" || (o.engine == "" && !o.build && s.Vxtest != nil && s.Vxtest())
	switch {
	case s.Self == "" || (!vxtest && !o.reuse):
		return ""
	case !vxtest:
		return quote(s.Self) + " go-test"
	case o.reuse:
		return quote(s.Self) + " go-test " + EngineWord + " " + ReuseWord
	}
	run := quote(s.Self) + " go-test " + EngineWord
	if o.overlap {
		run += " " + OverlapWord
	}
	if o.debug {
		run += " " + DebugWord
	}
	if o.cutInside {
		run += " " + CutWord
	}
	return run
}

func quote(s string) string {
	if safeWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func appendNote(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + "; " + b
}

func invalid(step, problem, fix string) error {
	return fmt.Errorf("step %q %s (fix: %s): %w", step, problem, fix, port.ErrInvalid)
}
