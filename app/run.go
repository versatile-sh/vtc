package app

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/core/plan"
	"github.com/versatile-sh/vtc/core/resource"
	"github.com/versatile-sh/vtc/core/shard"
	"github.com/versatile-sh/vtc/internal/report/term"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/trace"
	uiterm "github.com/versatile-sh/vtc/internal/tui/term"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

type runOptions struct {
	gate           string
	tasks          []string
	filters        []string
	affected       bool
	all            bool
	force          bool
	base           string
	plan           bool
	forceSelection bool
	jobs           int
	cpus           *float64
	memKiB         *int64
	serial         bool
	overlap        bool
	debug          bool
	label          string
	allowDirty     bool
	keepTmp        bool
	asJSON         bool
	executor       string
	cwd            string
	ui             string
	units          bool
	failureFirst   switchFlag
}

func parseRun(c command, args []string, cpus int) (runOptions, error) {
	o := runOptions{plan: c.name == "plan"}
	fs := flagSet(c)
	fs.Var((*stringsValue)(&o.filters), "filter", "")
	fs.BoolVar(&o.affected, "affected", false, "")
	fs.BoolVar(&o.all, "all", false, "")
	fs.BoolVar(&o.force, "force", false, "")
	fs.StringVar(&o.base, "base", "", "")
	fs.Var(sinceValue{base: &o.base, affected: &o.affected}, "since", "")
	fs.BoolVar(&o.forceSelection, "force-selection", false, "")
	jobs := defaultConcurrency(cpus)
	fs.StringVar(&jobs, "concurrency", jobs, "")
	fs.StringVar(&jobs, "jobs", jobs, "")
	var cpusText, memText string
	if o.plan {
		fs.BoolVar(&o.units, "units", false, "")
	}
	if !o.plan {
		fs.StringVar(&cpusText, "cpus", "", "")
		fs.StringVar(&memText, "mem", "", "")
		fs.StringVar(&o.label, "label", "", "")
		fs.BoolVar(&o.allowDirty, "allow-dirty", false, "")
		fs.BoolVar(&o.keepTmp, "keep-tmp", false, "")
		fs.StringVar(&o.executor, "executor", "local", "")
		fs.StringVar(&o.ui, "ui", "", "")
		fs.Var(&o.failureFirst, "failure-first", "")
	}
	fs.BoolVar(&o.overlap, "overlap", false, "")
	fs.BoolVar(&o.debug, "debug", false, "")
	fs.BoolVar(&o.serial, "serial", false, "")
	fs.StringVar(&o.gate, "gate", "", "")
	fs.BoolVar(&o.asJSON, "json", false, "")
	fs.StringVar(&o.cwd, "cwd", "", "")
	tasks, err := parseArgs(c, fs, args)
	if err != nil {
		return runOptions{}, err
	}
	o.tasks = tasks
	if o.jobs, err = concurrency(jobs, cpus); err != nil {
		return runOptions{}, err
	}
	if err := optional(cpusText, "--cpus", resource.ParseCPUs, &o.cpus); err != nil {
		return runOptions{}, err
	}
	if err := optional(memText, "--mem", resource.ParseMem, &o.memKiB); err != nil {
		return runOptions{}, err
	}
	return o, o.check()
}

func scope(g port.Gate, cfg port.Config, o runOptions) (port.Gate, error) {
	for _, t := range o.tasks {
		if err := knownStep(g, cfg, t, o.affected); err != nil {
			return port.Gate{}, err
		}
	}
	if len(o.tasks) == 0 {
		return g, nil
	}
	return plan.Select(g, o.tasks)
}

func knownStep(g port.Gate, cfg port.Config, step string, affected bool) error {
	if slices.ContainsFunc(g.Steps, func(s port.Step) bool { return s.ID == step }) {
		return nil
	}
	if base, _, ok := strings.Cut(step, "#"); ok {
		return badUsage(fmt.Sprintf("%q is a shard of %s; name the step %s, its shards belong to it", step, base, base))
	}
	if slices.ContainsFunc(cfg.Gates, func(other port.Gate) bool { return other.Name == step }) {
		return badUsage(fmt.Sprintf("%q is a gate, not a step of gate %s (fix: --gate %s)", step, g.Name, step))
	}
	msg := fmt.Sprintf("no step %q in gate %s: use one of %s", step, g.Name, strings.Join(ids(g), ", "))
	if affected {
		msg += fmt.Sprintf(" (--affected takes no value; to measure from %s use --base %s)", step, step)
	}
	return codedUsage(codeUnknownTarget, msg)
}

func (o runOptions) check() error {
	switch {
	case o.forceSelection && !o.affected:
		return badUsage("--force-selection needs --affected")
	case o.all && o.affected:
		return badUsage("--all runs every package and --affected only what a change reaches: use one of them")
	case o.base != "" && !o.affected:
		return badUsage("--base needs --affected (or use --since <rev>, which is both)")
	case o.serial && o.affected:
		return badUsage("--serial is the full reference run and takes no --affected")
	case o.ui != "" && !slices.Contains([]string{uiterm.UIAuto, uiterm.UIStream, uiterm.UITUI}, o.ui):
		return badUsage(fmt.Sprintf("--ui %q: use auto, tui or stream", o.ui))
	case o.serial && o.overlap:
		return badUsage("--serial is the full reference run and takes no --overlap: its unsplit commands run go test")
	case o.serial && o.debug:
		return badUsage("--serial is the full reference run and takes no --debug: its unsplit commands run go test")
	case o.serial && len(o.filters) > 0:
		return badUsage("--serial is the full reference run and takes no --filter: its unsplit commands would ignore the filter")
	}
	return nil
}

func (env Env) at(cwd string) (Env, error) {
	if cwd == "" {
		env.migrateState()
		return env, nil
	}
	dir := cwd
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(env.Dir, dir)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return Env{}, badUsage(fmt.Sprintf("--cwd %q is not a directory", cwd))
	}
	env.Dir = filepath.Clean(dir)
	env.migrateState()
	return env, nil
}

func planCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	return runOrPlan(ctx, env, planCommand, args, stdout, stderr)
}

func runCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	return runOrPlan(ctx, env, runCommand, args, stdout, stderr)
}

func runOrPlan(ctx context.Context, env Env, c command, args []string, stdout, stderr io.Writer) error {
	o, err := parseRun(c, args, env.CPUs)
	if err != nil {
		return err
	}
	if env, err = env.at(o.cwd); err != nil {
		return err
	}
	env.overlap = o.overlap
	env.debug = o.debug
	env.marks = true
	ctx = withGoEnvMemo(ctx)
	_, loading := trace.Start(ctx, "config", "load")
	cfg, err := loadConfig(env)
	loading.End()
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, o.gate)
	if err != nil {
		return err
	}
	scoped, err := scope(g, cfg, o)
	if err != nil {
		return err
	}
	pre := &listPrefetches{}
	if !o.plan {
		pre = prefetchListings(ctx, env, scoped)
	}
	defer pre.stop()
	vctx, validating := trace.Start(ctx, "validate", "splits")
	_, err = validateSplits(vctx, env, scoped)
	validating.End()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(shard.Steps(scoped), func(s port.Step) bool { return s.Split.By == gotestsplit.Name }) {
		env.build = readBuildMark(ctx, env)
	}
	nctx, selecting := trace.Start(ctx, "select", "narrow")
	work, err := narrow(nctx, env, scoped, cfg, o)
	selecting.End()
	if err != nil {
		return err
	}
	planned := map[string]bool{}
	for _, s := range shard.Steps(work.gate) {
		planned[s.ID] = len(work.only[s.ID]) == 0
	}
	pre.keep(planned)
	if o.plan {
		pctx, planning := trace.Start(ctx, "plan", "dry-run")
		defer planning.End()
		return dryRun(pctx, env, work, o, stdout, stderr)
	}
	executor, ok := env.Registry.Executors[o.executor]
	if !ok {
		return badUsage(fmt.Sprintf("unknown executor %q, known: %s", o.executor, strings.Join(slices.Sorted(maps.Keys(env.Registry.Executors)), ", ")))
	}
	cpus, memKiB, err := runBudget(env, cfg, o)
	if err != nil {
		return err
	}
	trace.Note(ctx, "jobs", int64(o.jobs))
	trace.Note(ctx, "host_cpus", int64(env.CPUs))
	trace.Note(ctx, "jobs", int64(o.jobs))
	trace.Note(ctx, "host_cpus", int64(env.CPUs))
	spec := runSpec{
		gate: work.gate, inputs: scoped, order: ids(scoped), only: work.only, onlyTests: work.onlyTests, unaffected: work.skipped, selection: work.selection,
		serial: o.serial, jobs: o.jobs, cpus: cpus, memKiB: memKiB, keepTmp: o.keepTmp, label: o.label, asJSON: o.asJSON,
		allowDirty: o.allowDirty, executor: executor, ui: chooseUI(env, o, stderr), failureFirst: !o.serial && o.failureFirst.orElse(!cfg.NoFailureFirst),
	}
	if work.last != nil {
		spec.start = &gitState{git: work.last.git, ok: true}
		spec.capture = work.last.capture()
	}
	seen := watchResults(env)
	if seen != nil {
		spec.observe = seen.add
	}
	printFiltered(liveOut(o.asJSON, stdout, stderr), work.filtered)
	printScope(liveOut(o.asJSON, stdout, stderr), work.allWhy)
	printWhole(liveOut(o.asJSON, stdout, stderr), work.whole)
	report, dir, err := execute(ctx, env, spec, stdout, stderr)
	if err != nil {
		return err
	}
	rctx, recording := trace.Start(ctx, "record", "last-pass")
	work.last.record(rctx, env, report, dir.Path, stderr)
	recording.End()
	env.build.record(report)
	afterRun(ctx, env, report, seen, stderr)
	if !report.Succeeded() {
		return errFailed
	}
	return nil
}

type narrowed struct {
	gate      port.Gate
	only      map[string][]string
	onlyTests map[string]map[string][]string
	skipped   []schema.StepRun
	selection *schema.Selection
	filtered  []filterLine
	whole     []filterLine
	last      *lastPass
	allWhy    string
}

type filterLine struct {
	id, text string
}

func narrow(ctx context.Context, env Env, g port.Gate, cfg port.Config, o runOptions) (narrowed, error) {
	out := narrowed{gate: g}
	switch {
	case o.affected:
	case o.all:
		out.allWhy = "--all"
	case o.force:
		out.allWhy = "--force"
	case o.serial:
		out.allWhy = "--serial, the reference run"
	}
	var filterOnly map[string][]string
	if len(o.filters) > 0 {
		var err error
		fctx, filtering := trace.Start(ctx, "select", "filter")
		out.gate, filterOnly, out.filtered, err = filterSteps(fctx, env, g, o)
		filtering.End()
		if err != nil {
			return narrowed{}, err
		}
	}
	if !o.affected && len(o.filters) == 0 {
		sctx, snapshot := trace.Start(ctx, "select", "last-pass-snapshot")
		out.last = snapshotFor(sctx, env, g)
		snapshot.End()
		if out.last == nil || o.all || o.force || o.serial || cfg.NoAffected {
			return out, nil
		}
		if why := runEveryThing(ctx, env); why != "" {
			out.allWhy = why
			return out, nil
		}
		lctx, since := trace.Start(ctx, "select", "since-last-pass")
		sel, err := selectSinceLastPass(lctx, env, g, out.last)
		since.End()
		if err != nil {
			return narrowed{}, err
		}
		if sel.selection != nil {
			out.gate, out.only, out.onlyTests, out.skipped, out.selection = sel.gate, sel.only, sel.onlyTests, sel.unaffected(), sel.selection
		}
		out.whole = sel.whole
		return out, nil
	}
	if !o.affected {
		out.only = filterOnly
		return out, nil
	}
	base := o.base
	if base == "" {
		var err error
		bctx, basing := trace.Start(ctx, "git", "default-base")
		base, err = defaultBase(bctx, env)
		basing.End()
		if err != nil {
			return narrowed{}, err
		}
		if out.allWhy = nothingNewOnDefault(ctx, env, base); out.allWhy != "" {
			out.only = filterOnly
			return out, nil
		}
	}
	actx, affecting := trace.Start(ctx, "select", "affected")
	sel, err := selectSteps(actx, env, out.gate, base, o.forceSelection)
	affecting.End()
	if err != nil {
		return narrowed{}, err
	}
	out.gate, out.only, out.skipped, out.selection = sel.gate, combine(sel.only, filterOnly, sel.gate), sel.unaffected(), sel.selection
	return out, nil
}

type defaultBrancher interface {
	DefaultBranch(ctx context.Context, dir string) (string, error)
}

func defaultBase(ctx context.Context, env Env) (string, error) {
	d, ok := env.Registry.Repo.(defaultBrancher)
	if !ok {
		return "", badUsage("this repository cannot name its default branch (fix: pass --base <rev>)")
	}
	return d.DefaultBranch(ctx, env.Dir)
}

func combine(selected, filtered map[string][]string, g port.Gate) map[string][]string {
	if len(filtered) == 0 {
		return selected
	}
	out := maps.Clone(selected)
	if out == nil {
		out = map[string][]string{}
	}
	for _, s := range g.Steps {
		f, narrowedByFilter := filtered[s.ID]
		if !narrowedByFilter {
			continue
		}
		sel, narrowedBySelection := selected[s.ID]
		if !narrowedBySelection {
			out[s.ID] = f
			continue
		}
		both := slices.DeleteFunc(slices.Clone(sel), func(p string) bool { return !slices.Contains(f, p) })
		if len(both) == 0 {
			both = f
		}
		out[s.ID] = both
	}
	return out
}

type packageLister interface {
	Packages(ctx context.Context, step port.Step, root string, patterns []string) ([]string, error)
}

func (env Env) lister(s port.Step) (packageLister, bool) {
	name := ""
	switch {
	case s.Select != nil:
		name = s.Select.By
	case s.Split != nil:
		name = s.Split.By
	}
	l, ok := env.Registry.Selectors[name].(packageLister)
	return l, ok && name != ""
}

func filterSteps(ctx context.Context, env Env, g port.Gate, o runOptions) (port.Gate, map[string][]string, []filterLine, error) {
	only := map[string][]string{}
	var keep []string
	var lines []filterLine
	for _, s := range g.Steps {
		named := slices.Contains(o.tasks, s.ID)
		l, ok := env.lister(s)
		if !ok {
			if named {
				keep = append(keep, s.ID)
			}
			continue
		}
		if s.Select != nil {
			if v, isV := env.Registry.Selectors[s.Select.By].(stepValidator); isV {
				if err := v.Validate(s); err != nil {
					return port.Gate{}, nil, nil, err
				}
			}
		}
		pkgs, err := l.Packages(ctx, s, env.Dir, o.filters)
		switch {
		case err != nil:
			lines = append(lines, filterLine{s.ID, "no package matches: " + err.Error()})
		case len(pkgs) == 0:
			lines = append(lines, filterLine{s.ID, "no package matches"})
		default:
			only[s.ID] = pkgs
			keep = append(keep, s.ID)
			lines = append(lines, filterLine{s.ID, fmt.Sprintf("%s: %s", plural(len(pkgs), "package"), names(pkgs))})
		}
		if named && len(pkgs) == 0 {
			keep = append(keep, s.ID)
		}
	}
	if len(keep) == 0 {
		return port.Gate{}, nil, nil, badUsage(fmt.Sprintf("--filter %s matches no package of any task (tasks with packages: %s)", strings.Join(o.filters, " "), strings.Join(withPackages(env, g), ", ")))
	}
	out, err := plan.Select(g, keep)
	if err != nil {
		return port.Gate{}, nil, nil, err
	}
	for _, s := range out.Steps {
		if !slices.Contains(keep, s.ID) {
			lines = append(lines, filterLine{s.ID, "runs whole: a kept task needs it"})
			delete(only, s.ID)
		}
	}
	return out, only, lines, nil
}

func withPackages(env Env, g port.Gate) []string {
	var out []string
	for _, s := range g.Steps {
		if _, ok := env.lister(s); ok {
			out = append(out, s.ID)
		}
	}
	if len(out) == 0 {
		return []string{"none"}
	}
	return out
}

func printFiltered(w io.Writer, lines []filterLine) {
	for _, l := range lines {
		fmt.Fprintf(w, "filter   %s  %s\n", l.id, l.text)
	}
}

func printScope(w io.Writer, why string) {
	if why != "" {
		fmt.Fprintf(w, "scope    all: %s\n", why)
	}
}

func runEveryThing(ctx context.Context, env Env) string {
	return fullRunEvent(env, func() string {
		name, err := defaultBase(ctx, env)
		if err != nil {
			return ""
		}
		return name
	})
}

func printWhole(w io.Writer, lines []filterLine) {
	for _, l := range lines {
		fmt.Fprintf(w, "whole    %s  %s\n", l.id, l.text)
	}
}

func dryRun(ctx context.Context, env Env, work narrowed, o runOptions, stdout, stderr io.Writer) error {
	g := work.gate
	var (
		splits []port.SplitSummary
		plans  map[string]port.SplitPlan
		err    error
	)
	switch {
	case len(g.Steps) == 0:
	case o.serial:
		g, err = wholeGate(ctx, env, g)
	default:
		g, splits, plans, err = expandPlans(ctx, env, g, o.jobs, work.only, work.onlyTests, nil, stderr)
	}
	if err != nil {
		return err
	}
	asJSON := o.asJSON
	if !asJSON {
		printFiltered(stdout, work.filtered)
	}
	view := port.PlanView{Gate: g.Name, Splits: splits, Shards: shardViews(g, plans), Selection: work.selection}
	if len(g.Steps) > 0 {
		view.Waves = plan.Waves(g)
	}
	if err := env.Registry.reporter(asJSON).Plan(stdout, view); err != nil || asJSON {
		return err
	}
	renderShards(stdout, term.PaletteFor(stdout, env.Environ), view, o.units)
	return nil
}

func optional[T any](text, flag string, parse func(string) (T, error), into **T) error {
	if text == "" {
		return nil
	}
	n, err := parse(text)
	if err != nil {
		return badUsage(flag + " " + err.Error())
	}
	*into = &n
	return nil
}
