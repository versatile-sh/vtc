package app

import (
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/tui/term"
)

type runOptions struct {
	tasks          []string
	gate           string
	filters        []string
	affected       bool
	all            bool
	base           string
	dry            string
	graph          bool
	graphFile      string
	force          bool
	noCache        bool
	forceSelection bool
	jobs           int
	cpus           float64
	memKiB         int64
	serial         bool
	failFast       bool
	only           bool
	outputLogs     string
	summarize      bool
	label          string
	allowDirty     bool
	keepTmp        bool
	asJSON         bool
	executor       string
	ui             string
	cwd            string
}

const (
	logsFull       = "full"
	logsErrorsOnly = "errors-only"
	logsNone       = "none"
)

func parseRun(args []string, cpus int) (runOptions, error) {
	o := runOptions{}
	fs := flagSet(runCommand)
	fs.Var((*stringsValue)(&o.filters), "filter", "")
	fs.BoolVar(&o.affected, "affected", false, "")
	fs.BoolVar(&o.all, "all", false, "")
	fs.StringVar(&o.base, "base", "", "")
	fs.Var(sinceValue{base: &o.base, affected: &o.affected}, "since", "")
	fs.Var(dryValue{mode: &o.dry}, "dry", "")
	fs.Var(dryValue{mode: &o.dry}, "dry-run", "")
	fs.Var(graphValue{on: &o.graph, file: &o.graphFile}, "graph", "")
	fs.BoolVar(&o.force, "force", false, "")
	fs.BoolVar(&o.noCache, "no-cache", false, "")
	fs.BoolVar(&o.forceSelection, "force-selection", false, "")
	jobs := defaultConcurrency(cpus)
	fs.StringVar(&jobs, "concurrency", jobs, "")
	fs.StringVar(&jobs, "jobs", jobs, "")
	cpusText := "0"
	fs.StringVar(&cpusText, "cpus", cpusText, "")
	memText := ""
	fs.StringVar(&memText, "mem", "", "")
	fs.BoolVar(&o.serial, "serial", false, "")
	fs.Var(continueValue{failFast: &o.failFast}, "continue", "")
	fs.BoolVar(&o.failFast, "fail-fast", false, "")
	fs.BoolVar(&o.only, "only", false, "")
	fs.StringVar(&o.outputLogs, "output-logs", logsFull, "")
	fs.BoolVar(&o.summarize, "summarize", false, "")
	fs.StringVar(&o.gate, "gate", "", "")
	fs.StringVar(&o.label, "label", "", "")
	fs.BoolVar(&o.allowDirty, "allow-dirty", false, "")
	fs.BoolVar(&o.keepTmp, "keep-tmp", false, "")
	fs.BoolVar(&o.asJSON, "json", false, "")
	fs.StringVar(&o.executor, "executor", "local", "")
	fs.StringVar(&o.ui, "ui", "", "")
	fs.StringVar(&o.cwd, "cwd", "", "")
	tasks, err := parseArgs(runCommand, fs, args)
	if err != nil {
		return runOptions{}, err
	}
	o.tasks = tasks
	if o.jobs, err = concurrency(jobs, cpus); err != nil {
		return runOptions{}, err
	}
	if o.cpus, err = parseCPUs(cpusText); err != nil {
		return runOptions{}, err
	}
	if o.memKiB, err = parseMem(memText); err != nil {
		return runOptions{}, err
	}
	if o.dry != "" && o.asJSON {
		o.dry = "json"
	}
	return o, o.check()
}

func (o runOptions) check() error {
	switch {
	case !slices.Contains([]string{logsFull, logsErrorsOnly, logsNone}, o.outputLogs):
		return badUsage(fmt.Sprintf("--output-logs %q: use full, errors-only or none", o.outputLogs))
	case o.forceSelection && !o.affected:
		return badUsage("--force-selection needs --affected")
	case o.all && o.affected:
		return badUsage("--all runs every package and --affected only what a change reaches: use one of them")
	case o.base != "" && !o.affected:
		return badUsage("--base needs --affected (or use --since <rev>, which is both)")
	case o.serial && o.affected:
		return badUsage("--serial is the full reference run and takes no --affected")
	case o.serial && len(o.filters) > 0:
		return badUsage("--serial is the full reference run and takes no --filter: its unsplit commands would ignore the filter")
	case o.ui != "" && o.ui != term.UIStream && o.ui != term.UITUI:
		return badUsage(fmt.Sprintf("--ui %q: use tui or stream", o.ui))
	case o.graph && o.dry != "":
		return badUsage("--graph prints the task graph and --dry the plan: use one of them")
	case o.only && len(o.tasks) == 0:
		return badUsage("--only runs the tasks named without the tasks they need: name at least one task")
	}
	for _, t := range o.tasks {
		if strings.HasPrefix(t, "-") {
			return badUsage(fmt.Sprintf("%q looks like a flag after a task name; it is not one of shinsoku run (see shinsoku run --help)", t))
		}
	}
	return nil
}

func (env Env) at(cwd string) (Env, error) {
	if cwd == "" {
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
	return env, nil
}

func planCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	return runCmd(ctx, env, append([]string{"--dry"}, args...), stdout, stderr)
}

func runCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	o, err := parseRun(args, env.CPUs)
	if err != nil {
		return err
	}
	if env, err = env.at(o.cwd); err != nil {
		return err
	}
	cfg, err := loadConfig(env)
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
	if _, err := validateSplits(ctx, env, scoped); err != nil {
		return err
	}
	work, err := narrow(ctx, env, scoped, cfg, o)
	if err != nil {
		return err
	}
	if o.graph {
		return graphRun(ctx, env, work.gate, o.graphFile, stdout)
	}
	if o.dry != "" {
		return dryRun(ctx, env, work, newCacheSpec(g, o), o, stdout, stderr)
	}
	executor, ok := env.Registry.Executors[o.executor]
	if !ok {
		return badUsage(fmt.Sprintf("unknown executor %q, known: %s", o.executor, strings.Join(slices.Sorted(maps.Keys(env.Registry.Executors)), ", ")))
	}
	spec := runSpec{
		gate: work.gate, inputs: scoped, order: ids(scoped), only: work.only, unaffected: work.skipped, selection: work.selection,
		serial: o.serial, jobs: o.jobs, cpus: o.cpus, memKiB: o.memKiB, failFast: o.failFast, keepTmp: o.keepTmp, label: o.label, asJSON: o.asJSON,
		allowDirty: o.allowDirty, executor: executor, logs: o.outputLogs, summarize: o.summarize, cache: newCacheSpec(g, o),
	}
	if work.last != nil {
		spec.start = &gitState{git: work.last.git, ok: true}
	}
	spec.ui = chooseUI(env, o, cfg, stderr)
	printFiltered(liveOut(o.asJSON, stdout, stderr), work.filtered, o.outputLogs)
	printWhole(liveOut(o.asJSON, stdout, stderr), work.whole, o.outputLogs)
	report, _, err := execute(ctx, env, spec, stdout, stderr)
	if err != nil {
		return err
	}
	work.last.record(env, report, stderr)
	if !report.Succeeded() {
		return errFailed
	}
	return nil
}

func scope(g port.Gate, cfg port.Config, o runOptions) (port.Gate, error) {
	for _, t := range o.tasks {
		if err := knownTask(g, cfg, t, o.affected); err != nil {
			return port.Gate{}, err
		}
	}
	switch {
	case len(o.tasks) == 0:
		return g, nil
	case o.only:
		return plan.Only(g, o.tasks)
	default:
		return plan.Select(g, o.tasks)
	}
}

func knownTask(g port.Gate, cfg port.Config, task string, affected bool) error {
	if slices.ContainsFunc(g.Steps, func(s port.Step) bool { return s.ID == task }) {
		return nil
	}
	if base, _, ok := strings.Cut(task, "#"); ok {
		return badUsage(fmt.Sprintf("%q is a shard of %s; name the task %s, its shards belong to it", task, base, base))
	}
	if slices.ContainsFunc(cfg.Gates, func(other port.Gate) bool { return other.Name == task }) {
		return badUsage(fmt.Sprintf("%q is a gate, not a task of gate %s (fix: --gate %s)", task, g.Name, task))
	}
	msg := fmt.Sprintf("no task %q in gate %s: use one of %s", task, g.Name, strings.Join(ids(g), ", "))
	if affected {
		msg += fmt.Sprintf(" (--affected takes no value; to measure from %s use --base %s)", task, task)
	}
	return badUsage(msg)
}

type narrowed struct {
	gate      port.Gate
	only      map[string][]string
	skipped   []schema.StepRun
	selection *schema.Selection
	filtered  []filterLine
	whole     []filterLine
	last      *lastPass
}

type filterLine struct {
	id, text string
}

func narrow(ctx context.Context, env Env, g port.Gate, cfg port.Config, o runOptions) (narrowed, error) {
	out := narrowed{gate: g}
	var filterOnly map[string][]string
	if len(o.filters) > 0 {
		var err error
		if out.gate, filterOnly, out.filtered, err = filterSteps(ctx, env, g, o); err != nil {
			return narrowed{}, err
		}
	}
	if !o.affected && len(o.filters) == 0 {
		out.last = snapshotFor(ctx, env, g)
		if out.last == nil || o.all || o.force || o.serial || cfg.NoAffected {
			return out, nil
		}
		sel, err := selectSinceLastPass(ctx, env, g, out.last)
		if err != nil {
			return narrowed{}, err
		}
		if sel.selection != nil {
			out.gate, out.only, out.skipped, out.selection = sel.gate, sel.only, sel.unaffected(), sel.selection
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
		if base, err = defaultBase(ctx, env); err != nil {
			return narrowed{}, err
		}
	}
	sel, err := selectSteps(ctx, env, out.gate, base, o.forceSelection)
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

func printFiltered(w io.Writer, lines []filterLine, logs string) {
	if logs != logsFull {
		return
	}
	for _, l := range lines {
		fmt.Fprintf(w, "filter   %s  %s\n", l.id, l.text)
	}
}

func printWhole(w io.Writer, lines []filterLine, logs string) {
	if logs != logsFull {
		return
	}
	for _, l := range lines {
		fmt.Fprintf(w, "whole    %s  %s\n", l.id, l.text)
	}
}

func dryRun(ctx context.Context, env Env, work narrowed, cached *cacheSpec, o runOptions, stdout, stderr io.Writer) error {
	g := work.gate
	var (
		splits []port.SplitSummary
		err    error
	)
	cacheGate := g
	switch {
	case len(g.Steps) == 0:
	case o.serial:
		g, err = wholeGate(ctx, env, g)
		cacheGate = g
	default:
		g, splits, err = expandGate(ctx, env, g, o.jobs, work.only, nil, stderr)
	}
	if err != nil {
		return err
	}
	asJSON := o.dry == "json"
	if !asJSON {
		printFiltered(stdout, work.filtered, logsFull)
	}
	view := port.PlanView{Gate: g.Name, Splits: splits, Selection: work.selection}
	if len(g.Steps) > 0 {
		view.Waves = plan.Waves(g)
		if cached != nil {
			if view.Cache, err = planCache(ctx, env, cached, cacheGate, o.serial, stderr); err != nil {
				return err
			}
		}
	}
	return env.Registry.reporter(asJSON).Plan(stdout, view)
}

func parseCPUs(text string) (float64, error) {
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, badUsage(fmt.Sprintf("--cpus %q: give a number of cores, or 0 for no CPU limit", text))
	}
	return n, nil
}

func parseMem(text string) (int64, error) {
	if text == "" {
		return 0, nil
	}
	digits := strings.TrimRight(strings.ToLower(text), "kmgtib")
	unit := strings.TrimPrefix(strings.ToLower(text), digits)
	factor, ok := map[string]float64{"": 1.0 / 1024, "k": 1, "kb": 1, "kib": 1, "m": 1 << 10, "mb": 1 << 10, "mib": 1 << 10, "g": 1 << 20, "gb": 1 << 20, "gib": 1 << 20, "t": 1 << 30, "tb": 1 << 30, "tib": 1 << 30, "b": 1.0 / 1024}[unit]
	n, err := strconv.ParseFloat(digits, 64)
	if !ok || err != nil || n <= 0 || math.IsInf(n, 0) || math.IsNaN(n) {
		return 0, badUsage(fmt.Sprintf("--mem %q: give a size above 0 such as 512M or 2G", text))
	}
	return max(1, int64(n*factor)), nil
}
