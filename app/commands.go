package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/core/compare"
	"github.com/versatile-sh/vtc/core/resource"
	"github.com/versatile-sh/vtc/core/sched"
	"github.com/versatile-sh/vtc/core/shard"
	textreport "github.com/versatile-sh/vtc/internal/report/text"
	"github.com/versatile-sh/vtc/internal/store/fs"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/internal/tui/term"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const defaultGate = "check"

func (env Env) store() fs.Store {
	env.migrateState()
	return fs.Store{Root: filepath.Join(env.Dir, ".vtc", "runs")}
}

const runnerConfigMessage = "%s is the configuration of the task runner (versatile-sh/shinsoku), which vtc does not read (fix: use vtc.yml; a file vtc wrote under its old name only needs renaming to vtc.yml)"

var runnerConfigs = []string{"shinsoku.json", "shinsoku.yml"}

func loadConfig(env Env) (port.Config, error) {
	env.migrateState()
	f := env.Registry.Formats[0]
	file := f.File()
	data, err := os.ReadFile(filepath.Join(env.Dir, file))
	if errors.Is(err, os.ErrNotExist) {
		for _, runner := range runnerConfigs {
			if exists(filepath.Join(env.Dir, runner)) {
				return port.Config{}, codedUsage(codeRunnerConfig, fmt.Sprintf(runnerConfigMessage, runner))
			}
		}
		return port.Config{}, coded(codeNoConfig, fmt.Errorf("no %s in %s (fix: vtc init)", file, env.Dir))
	}
	if err != nil {
		return port.Config{}, err
	}
	return f.Parse(file, data)
}

func pickGate(cfg port.Config, name string) (port.Gate, error) {
	names := make([]string, len(cfg.Gates))
	for i, g := range cfg.Gates {
		names[i] = g.Name
		if g.Name == name {
			return g, nil
		}
	}
	if name == "" && len(cfg.Gates) == 1 {
		return cfg.Gates[0], nil
	}
	if name == "" {
		if i := slices.Index(names, defaultGate); i >= 0 {
			return cfg.Gates[i], nil
		}
		return port.Gate{}, codedUsage(codeGate, "several gates and none is called check: pass --gate with one of "+strings.Join(names, ", "))
	}
	return port.Gate{}, codedUsage(codeGate, fmt.Sprintf("no gate %q in the configuration: use one of %s", name, strings.Join(names, ", ")))
}

func oneOptional(positional []string, what string) (string, error) {
	switch len(positional) {
	case 0:
		return "", nil
	case 1:
		return positional[0], nil
	default:
		return "", badUsage(fmt.Sprintf("expected at most one %s, got %s", what, strings.Join(positional, " ")))
	}
}

type runSpec struct {
	gate       port.Gate
	inputs     port.Gate
	order      []string
	only       map[string][]string
	onlyTests  map[string]map[string][]string
	unaffected []schema.StepRun
	selection  *schema.Selection
	serial     bool
	jobs       int
	cpus       float64
	memKiB     int64
	keepTmp    bool
	label      string
	asJSON     bool
	allowDirty bool
	executor   port.Executor
	reuse      *reuse
	start      *gitState
	ui         string
	observe    func(id string, got port.ShardResults)
	capture    map[string]bool

	failureFirst bool
}

func execute(ctx context.Context, env Env, spec runSpec, stdout, stderr io.Writer) (schema.Report, port.RunDir, error) {
	ctx, executing := trace.Start(ctx, "execute", spec.gate.Name)
	defer executing.End()
	live := &lockedWriter{w: liveOut(spec.asJSON, stdout, stderr)}
	detail := io.Writer(live)
	g := spec.gate
	inputs, starts := make(chan string, 1), make(chan gitState, 1)
	go func() {
		ictx, hashing := trace.Start(ctx, "inputs", "hash")
		h := inputsHash(ictx, env, spec.inputs)
		hashing.End()
		inputs <- h
	}()
	go func() {
		if spec.start != nil {
			starts <- *spec.start
			return
		}
		hctx, heading := trace.Start(ctx, "git", "head")
		git, ok := env.Registry.Repo.Head(hctx, env.Dir)
		heading.End()
		starts <- gitState{git, ok}
	}()
	ranks := make(chan func(port.Step) int, 1)
	go func() {
		var rank func(port.Step) int
		if spec.failureFirst && len(g.Steps) > 0 {
			rank, _ = failureFirst(env, g.Name)
		}
		ranks <- rank
	}()
	vctx, validating := trace.Start(ctx, "validate", "splits")
	wholes, err := validateSplits(vctx, env, g)
	validating.End()
	if err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	if spec.serial {
		g = shard.Whole(g, wholes)
	}
	cctx, isolating := trace.Start(ctx, "isolation", "check")
	err = checkIsolation(cctx, env, g, spec.allowDirty)
	isolating.End()
	if err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	if err := ignoreStateDir(env.Dir); err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	mode, jobs := schema.ModeParallel, spec.jobs
	if spec.serial {
		mode, jobs = schema.ModeSerial, 1
	}
	report := schema.Report{Schema: schema.Version, Tool: "vtc", Version: Version, Gate: g.Name, Label: spec.label, Mode: mode, Jobs: jobs, HostCPUs: env.CPUs, Selection: spec.selection}
	start := <-starts
	head := "nogit"
	if start.ok {
		report.Git = &start.git
		head = cmp.Or(start.git.Head, "nocommit")
	}
	report.Inputs, report.Start = <-inputs, env.Now().UTC()
	store := env.store()
	dir, err := store.Create(runName(env.Now(), head, mode, spec.label))
	if err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	report.Name = dir.Name
	if err := store.Save(dir, report); err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	trace.File(ctx, "write", filepath.Join(dir.Path, fs.ReportFile))
	trace.File(ctx, "write", filepath.Join(dir.Path, fs.ReportFile))
	shown := func(path string) string {
		if rel, err := filepath.Rel(env.Dir, path); err == nil {
			return filepath.ToSlash(rel)
		}
		return filepath.ToSlash(path)
	}
	fmt.Fprintf(live, "%s: %d steps, %s, run %s\n", g.Name, len(g.Steps), modeText(mode, jobs), shown(dir.Path))
	printSelection(detail, spec.selection)
	feed := newRecordFeed(env, g)
	if len(g.Steps) == 0 {
		report.Start, report.Status, report.Steps = env.Now().UTC(), schema.StatusUnaffected, ordered(spec.order, spec.unaffected)
	} else {
		runner := newStepRunner(env, spec.executor, dir)
		runner.jobs, runner.keepTmp, runner.live, runner.wholes, runner.prefix = jobs, spec.keepTmp, detail, wholes, projectPrefix(ctx, env)
		runner.reference = spec.serial
		runner.only, runner.onlyTests, runner.reuse, runner.splits = spec.only, spec.onlyTests, spec.reuse, splitSteps(spec.gate)
		runner.capture, runner.observe = spec.capture, feed.observe(spec.observe)
		s := sched.Scheduler{
			Now:      env.Now,
			Observer: textreport.Live{W: live, Log: func(id string) string { return shown(runner.log(id)) }},
			Run:      runner.run,
			Split:    runner,
		}
		opts := sched.Options{Jobs: jobs, Serial: spec.serial, Budget: resourceBudget(env, g.Name, spec)}
		if rank := <-ranks; rank != nil {
			opts.Rank, report.Order = rank, schema.OrderFailureFirst
		}
		var res sched.Result
		sctx, scheduling := trace.Start(ctx, "schedule", g.Name)
		scheduling.Int("steps", int64(len(g.Steps)))
		scheduling.Int("jobs", int64(jobs))
		if spec.ui == term.UITUI {
			res = runInTerminal(sctx, env, s, g, opts, live, liveOut(spec.asJSON, stdout, stderr), term.Config{Color: useColor(env), RunPath: shown(dir.Path), LogPath: runner.log, Results: runner.results, Units: runner.unitCount, Shown: shown})
		} else {
			res = s.Execute(sctx, g, opts)
		}
		scheduling.End()
		report.Start, report.WallMS, report.Status, report.FirstFailure = res.Start.UTC(), res.Wall.Milliseconds(), res.Status, res.FirstFailure
		runner.finish(res.Steps)
		if report.Git != nil {
			ectx, ending := trace.Start(ctx, "git", "end-head")
			end, _ := env.Registry.Repo.Head(ectx, env.Dir)
			ending.End()
			report.Git.EndTree = endState(end)
		}
		tctx, timing := trace.Start(ctx, "report", "times")
		runner.collect.save(tctx, detail, shown)
		timing.End()
		report.Steps = res.Steps
		if spec.order != nil {
			report.Steps = ordered(spec.order, res.Steps, spec.unaffected)
		}
	}
	_, writing := trace.Start(ctx, "report", "write")
	err = store.Save(dir, report)
	writing.End()
	if err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	trace.File(ctx, "write", filepath.Join(dir.Path, fs.ReportFile))
	feed.write(ctx, env, report, stderr)
	if spec.asJSON {
		if err := env.Registry.reporter(true).Run(stdout, dir, report); err != nil {
			return schema.Report{}, port.RunDir{}, err
		}
		return report, dir, nil
	}
	if report.Status == schema.StatusUnaffected {
		fmt.Fprintf(live, "NOTHING AFFECTED: %s unaffected, none ran: vtc report %s\n", plural(len(report.Steps), "step"), dir.Name)
		return report, dir, nil
	}
	counts := countsText(report.Steps)
	fmt.Fprintf(live, "%s in %s%s%s: vtc report %s\n", strings.ToUpper(string(report.Status)), textDuration(report.WallMS), counts, firstFailureSuffix(report.FirstFailure), dir.Name)
	return report, dir, nil
}

func reportCmd(env Env, args []string, stdout, stderr io.Writer) error {
	c, _ := findCommand("report")
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	asHTML := fs.Bool("html", false, "")
	out := fs.String("out", "", "")
	runs := fs.Int("runs", defaultRuns, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	if *asHTML {
		if len(positional) > 0 || *asJSON || *runs < 1 {
			return badUsage("report --html takes no run, no --json and --runs of at least 1 (see vtc help report)")
		}
		return writeDashboard(env, *out, *runs, stdout)
	}
	ref, err := oneOptional(positional, "run")
	if err != nil {
		return err
	}
	store := env.store()
	var (
		r   schema.Report
		dir port.RunDir
	)
	if ref == "" {
		r, dir, err = store.Latest()
	} else {
		r, dir, err = store.Load(ref)
	}
	if err != nil {
		return err
	}
	if r.Status == "" {
		return unfinished(dir.Name)
	}
	return env.Registry.reporter(*asJSON).Run(stdout, dir, r)
}

func unfinished(name string) error {
	return coded(codeUnfinished, fmt.Errorf("run %s did not finish: it is still running, or vtc was stopped before it wrote the result", name))
}

func compareCmd(env Env, args []string, stdout, stderr io.Writer) error {
	c, _ := findCommand("compare")
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	allowTree := fs.Bool("allow-different-tree", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	a, dirA, b, dirB, err := comparedRuns(env.store(), positional)
	if err != nil {
		return err
	}
	if len(positional) < 2 && !*asJSON {
		fmt.Fprintf(stdout, "comparing %s (%s) with %s (%s)\n", a.Name, a.Mode, b.Name, b.Mode)
	}
	if err := refuseCached(a, b); err != nil {
		return err
	}
	var tests compare.Tests
	if tests.A, err = resultsOf(a, dirA, env.Registry); err != nil {
		return err
	}
	if tests.B, err = resultsOf(b, dirB, env.Registry); err != nil {
		return err
	}
	cmpd := compare.RunsWith(a, b, tests, compare.Options{AllowDifferentTree: *allowTree})
	if err := env.Registry.reporter(*asJSON).Compare(stdout, cmpd); err != nil {
		return err
	}
	if !compare.Same(cmpd) {
		return errFailed
	}
	return nil
}

func comparedRuns(store fs.Store, refs []string) (schema.Report, port.RunDir, schema.Report, port.RunDir, error) {
	var (
		a, b       schema.Report
		dirA, dirB port.RunDir
		err        error
	)
	switch len(refs) {
	case 0:
		if a, dirA, err = store.LatestWhere(func(r schema.Report) bool { return r.Mode == schema.ModeSerial }); err != nil {
			return a, dirA, b, dirB, fmt.Errorf("no serial run to compare against (fix: vtc run --serial --label reference): %w", err)
		}
		b, dirB, err = store.LatestWhere(func(r schema.Report) bool { return r.Mode == schema.ModeParallel && r.Selection == nil })
		if err != nil {
			return a, dirA, b, dirB, fmt.Errorf("no full parallel run to compare (fix: vtc run --all): %w", err)
		}
	case 1:
		if a, dirA, err = store.Load(refs[0]); err != nil {
			return a, dirA, b, dirB, err
		}
		b, dirB, err = store.LatestWhere(func(r schema.Report) bool { return r.Name != a.Name })
		if err != nil {
			return a, dirA, b, dirB, fmt.Errorf("no other run to compare %s with: %w", a.Name, err)
		}
	case 2:
		if a, dirA, err = store.Load(refs[0]); err != nil {
			return a, dirA, b, dirB, err
		}
		b, dirB, err = store.Load(refs[1])
	default:
		err = badUsage("compare takes at most two runs: vtc compare [runA [runB]]")
	}
	return a, dirA, b, dirB, err
}

var nonLabel = regexp.MustCompile(`[^a-z0-9]+`)

func runName(now time.Time, head string, mode schema.Mode, label string) string {
	name := fmt.Sprintf("%s-%s-%s", now.UTC().Format("20060102T150405Z"), head, mode)
	if l := strings.Trim(nonLabel.ReplaceAllString(strings.ToLower(label), "-"), "-"); l != "" {
		if len(l) > 40 {
			l = strings.TrimRight(l[:40], "-")
		}
		name += "-" + l
	}
	return name
}

func modeText(mode schema.Mode, jobs int) string {
	if mode == schema.ModeSerial {
		return "serial"
	}
	return fmt.Sprintf("parallel, %d jobs", jobs)
}

func textDuration(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	if d >= time.Minute {
		return d.Round(time.Second).String()
	}
	return d.Round(10 * time.Millisecond).String()
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func resourceBudget(env Env, gate string, spec runSpec) sched.Budget {
	if spec.serial || (spec.cpus <= 0 && spec.memKiB <= 0) {
		return sched.Budget{}
	}
	known := resource.Estimates(gateRuns(env, gate))
	return sched.Budget{CPUs: spec.cpus, MemKiB: spec.memKiB, Estimate: func(id string) (resource.Estimate, bool) {
		e, ok := known[id]
		return e, ok
	}}
}

func endState(end schema.Git) string {
	if end.Tree != "" {
		return end.Tree
	}
	return schema.Unhashable + cmp.Or(end.TreeError, "the repository could not be read")
}

type gitState struct {
	git schema.Git
	ok  bool
}

const recordedCached schema.Status = "cached"

func refuseCached(runs ...schema.Report) error {
	for _, r := range runs {
		if r.Status == recordedCached || slices.ContainsFunc(r.Steps, func(s schema.StepRun) bool { return s.Status == recordedCached }) {
			return fmt.Errorf("run %s was recorded by a build with a result cache, which vtc does not have (fix: rerun it)", r.Name)
		}
	}
	return nil
}

func countsText(steps []schema.StepRun) string {
	unaffected := 0
	for _, s := range steps {
		if s.Status == schema.StatusUnaffected {
			unaffected++
		}
	}
	if unaffected == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d ran, %d unaffected)", len(steps)-unaffected, unaffected)
}
