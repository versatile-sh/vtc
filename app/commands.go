package app

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/core/compare"
	"github.com/versatile-sh/shinsoku/core/resource"
	"github.com/versatile-sh/shinsoku/core/sched"
	"github.com/versatile-sh/shinsoku/core/shard"
	"github.com/versatile-sh/shinsoku/port"
	textreport "github.com/versatile-sh/shinsoku/report/text"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/store/fs"
	"github.com/versatile-sh/shinsoku/tui/term"
)

const defaultGate = "check"

func (env Env) store() fs.Store {
	return fs.Store{Root: filepath.Join(env.Dir, ".shinsoku", "runs")}
}

func loadConfig(env Env) (port.Config, error) {
	var found []port.ConfigFormat
	for _, f := range env.Registry.Formats {
		if _, err := os.Stat(filepath.Join(env.Dir, f.File())); err == nil {
			found = append(found, f)
		}
	}
	switch len(found) {
	case 0:
		return port.Config{}, fmt.Errorf("no %s in %s (fix: shinsoku init)", strings.Join(formatFiles(env), " or "), env.Dir)
	case 1:
	default:
		return port.Config{}, badUsage(fmt.Sprintf("both %s and %s are in %s, and shinsoku reads one (fix: keep one of them)", found[0].File(), found[1].File(), env.Dir))
	}
	data, err := os.ReadFile(filepath.Join(env.Dir, found[0].File()))
	if err != nil {
		return port.Config{}, err
	}
	return found[0].Parse(found[0].File(), data)
}

func formatFiles(env Env) []string {
	out := make([]string, len(env.Registry.Formats))
	for i, f := range env.Registry.Formats {
		out[i] = f.File()
	}
	return out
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
		return port.Gate{}, badUsage("several gates and none is called check: pass --gate with one of " + strings.Join(names, ", "))
	}
	return port.Gate{}, badUsage(fmt.Sprintf("no gate %q in the configuration: use one of %s", name, strings.Join(names, ", ")))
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
	unaffected []schema.StepRun
	selection  *schema.Selection
	serial     bool
	jobs       int
	cpus       float64
	memKiB     int64
	failFast   bool
	keepTmp    bool
	label      string
	asJSON     bool
	allowDirty bool
	executor   port.Executor
	reuse      *reuse
	start      *gitState
	logs       string
	summarize  bool
	cache      *cacheSpec
	ui         string
}

func execute(ctx context.Context, env Env, spec runSpec, stdout, stderr io.Writer) (schema.Report, port.RunDir, error) {
	live := &lockedWriter{w: liveOut(spec.asJSON, stdout, stderr)}
	detail := io.Writer(live)
	if spec.logs != "" && spec.logs != logsFull {
		detail = io.Discard
	}
	g := spec.gate
	inputs, starts := make(chan string, 1), make(chan gitState, 1)
	go func() { inputs <- inputsHash(ctx, env, spec.inputs) }()
	go func() {
		if spec.start != nil {
			starts <- *spec.start
			return
		}
		git, ok := env.Registry.Repo.Head(ctx, env.Dir)
		starts <- gitState{git, ok}
	}()
	wholes, err := validateSplits(ctx, env, g)
	if err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	if spec.serial {
		g = shard.Whole(g, wholes)
	}
	if err := checkIsolation(ctx, env, g, spec.allowDirty); err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	if err := ignoreStateDir(env.Dir); err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	mode, jobs := schema.ModeParallel, spec.jobs
	if spec.serial {
		mode, jobs = schema.ModeSerial, 1
	}
	report := schema.Report{Schema: schema.Version, Tool: "shinsoku", Version: Version, Gate: g.Name, Label: spec.label, Mode: mode, Jobs: jobs, FailFast: spec.failFast, HostCPUs: env.CPUs, Selection: spec.selection}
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
	shown := func(path string) string {
		if rel, err := filepath.Rel(env.Dir, path); err == nil {
			return rel
		}
		return path
	}
	fmt.Fprintf(live, "%s: %d steps, %s, run %s\n", g.Name, len(g.Steps), modeText(mode, jobs), shown(dir.Path))
	printSelection(detail, spec.selection)
	if len(g.Steps) == 0 {
		report.Start, report.Status, report.Steps = env.Now().UTC(), schema.StatusUnaffected, ordered(spec.order, spec.unaffected)
	} else {
		runner := newStepRunner(env, spec.executor, dir)
		runner.gate = g.Name
		runner.jobs, runner.keepTmp, runner.live, runner.wholes, runner.prefix = jobs, spec.keepTmp, detail, wholes, projectPrefix(ctx, env)
		runner.only, runner.reuse, runner.splits = spec.only, spec.reuse, splitSteps(spec.gate)
		if spec.cache != nil {
			if runner.cache, err = openCache(ctx, env, spec.cache, g, report, spec.serial, live); err != nil {
				return schema.Report{}, port.RunDir{}, err
			}
		}
		s := sched.Scheduler{
			Now:      env.Now,
			Observer: liveLines{inner: cacheObserver{inner: textreport.Live{W: live, Log: func(id string) string { return shown(runner.log(id)) }}, rc: runner.cache, w: live}, logs: spec.logs},
			Run:      runner.run,
			Split:    runner,
		}
		opts := sched.Options{Jobs: jobs, Serial: spec.serial, FailFast: spec.failFast, Budget: resourceBudget(env, g.Name, spec)}
		var res sched.Result
		if spec.ui == term.UITUI {
			res = runInTerminal(ctx, env, s, g, opts, live, liveOut(spec.asJSON, stdout, stderr), term.Config{Color: useColor(env), RunPath: shown(dir.Path), LogPath: runner.log, Shown: shown})
		} else {
			res = s.Execute(ctx, g, opts)
		}
		report.Start, report.WallMS, report.Status = res.Start.UTC(), res.Wall.Milliseconds(), res.Status
		runner.finish(res.Steps)
		if report.Git != nil {
			end, _ := env.Registry.Repo.Head(ctx, env.Dir)
			report.Git.EndTree = endState(end)
		}
		runner.collect.save(detail, shown)
		report.Steps = res.Steps
		if spec.order != nil {
			report.Steps = ordered(spec.order, res.Steps, spec.unaffected)
		}
		if err := runner.cache.commit(ctx, &report); err != nil {
			return schema.Report{}, port.RunDir{}, err
		}
		runner.cache.finish(report.Steps)
		report.Status = cachedStatus(report.Status, report.Steps)
	}
	if err := store.Save(dir, report); err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	if spec.summarize {
		fmt.Fprintf(live, "summary  %s\n", shown(filepath.Join(dir.Path, fs.ReportFile)))
	}
	if spec.asJSON {
		if err := env.Registry.reporter(true).Run(stdout, dir, report); err != nil {
			return schema.Report{}, port.RunDir{}, err
		}
		return report, dir, nil
	}
	if report.Status == schema.StatusUnaffected {
		fmt.Fprintf(live, "NOTHING AFFECTED: %s unaffected, none ran: shinsoku report %s\n", plural(len(report.Steps), "step"), dir.Name)
		return report, dir, nil
	}
	if report.Status == schema.StatusCached {
		fmt.Fprintf(live, "ALL CACHED: no step ran, every result was served from the cache%s: shinsoku report %s\n", countsText(report.Steps), dir.Name)
		return report, dir, nil
	}
	counts := countsText(report.Steps)
	fmt.Fprintf(live, "%s in %s%s: shinsoku report %s\n", strings.ToUpper(string(report.Status)), textDuration(report.WallMS), counts, dir.Name)
	return report, dir, nil
}

type liveLines struct {
	inner sched.Observer
	logs  string
}

func (l liveLines) Started(s port.Step) {
	if l.logs == "" || l.logs == logsFull {
		l.inner.Started(s)
	}
}

func (l liveLines) Finished(r schema.StepRun) {
	switch {
	case l.logs == logsNone:
	case l.logs == logsErrorsOnly && (r.Status == schema.StatusPassed || r.Status == schema.StatusUnaffected):
	default:
		l.inner.Finished(r)
	}
}

func reportCmd(env Env, args []string, stdout, stderr io.Writer) error {
	c, _ := findCommand("report")
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if env, err = env.at(*cwd); err != nil {
		return err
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
	return fmt.Errorf("run %s did not finish: it is still running, or shinsoku was stopped before it wrote the result", name)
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
	a, notesA := forCompare(a)
	b, notesB := forCompare(b)
	var tests compare.Tests
	if tests.A, err = resultsOf(a, dirA, env.Registry); err != nil {
		return err
	}
	if tests.B, err = resultsOf(b, dirB, env.Registry); err != nil {
		return err
	}
	cmpd := compare.RunsWith(a, b, tests, compare.Options{AllowDifferentTree: *allowTree})
	cmpd.Notes = append(cmpd.Notes, append(notesA, notesB...)...)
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
			return a, dirA, b, dirB, fmt.Errorf("no serial run to compare against (fix: shinsoku run --serial --label reference): %w", err)
		}
		b, dirB, err = store.LatestWhere(func(r schema.Report) bool { return r.Mode == schema.ModeParallel && r.Selection == nil })
		if err != nil {
			return a, dirA, b, dirB, fmt.Errorf("no full parallel run to compare (fix: shinsoku run --all): %w", err)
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
		err = badUsage("compare takes at most two runs: shinsoku compare [runA [runB]]")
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
	runs, _ := env.store().Reports(func(r schema.Report) bool { return r.Gate == gate })
	known := resource.Estimates(runs)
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
