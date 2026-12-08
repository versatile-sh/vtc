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
	"github.com/versatile-sh/shinsoku/report/term"
	"github.com/versatile-sh/shinsoku/schema"
	uiterm "github.com/versatile-sh/shinsoku/tui/term"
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
	cpus           float64
	memKiB         int64
	serial         bool
	label          string
	allowDirty     bool
	keepTmp        bool
	asJSON         bool
	executor       string
	cwd            string
	ui             string
	units          bool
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
	cpusText, memText := "0", ""
	if o.plan {
		fs.BoolVar(&o.units, "units", false, "")
	}
	if !o.plan {
		fs.StringVar(&cpusText, "cpus", cpusText, "")
		fs.StringVar(&memText, "mem", "", "")
		fs.StringVar(&o.label, "label", "", "")
		fs.BoolVar(&o.allowDirty, "allow-dirty", false, "")
		fs.BoolVar(&o.keepTmp, "keep-tmp", false, "")
		fs.StringVar(&o.executor, "executor", "local", "")
		fs.StringVar(&o.ui, "ui", "", "")
	}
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
	if o.cpus, err = parseCPUs(cpusText); err != nil {
		return runOptions{}, err
	}
	if o.memKiB, err = parseMem(memText); err != nil {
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
	return badUsage(msg)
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
	case o.serial && len(o.filters) > 0:
		return badUsage("--serial is the full reference run and takes no --filter: its unsplit commands would ignore the filter")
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
	ctx = withGoEnvMemo(ctx)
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
	if o.plan {
		return dryRun(ctx, env, work, o, stdout, stderr)
	}
	executor, ok := env.Registry.Executors[o.executor]
	if !ok {
		return badUsage(fmt.Sprintf("unknown executor %q, known: %s", o.executor, strings.Join(slices.Sorted(maps.Keys(env.Registry.Executors)), ", ")))
	}
	spec := runSpec{
		gate: work.gate, inputs: scoped, order: ids(scoped), only: work.only, onlyTests: work.onlyTests, unaffected: work.skipped, selection: work.selection,
		serial: o.serial, jobs: o.jobs, cpus: o.cpus, memKiB: o.memKiB, keepTmp: o.keepTmp, label: o.label, asJSON: o.asJSON,
		allowDirty: o.allowDirty, executor: executor, ui: chooseUI(env, o, stderr),
	}
	if work.last != nil {
		spec.start = &gitState{git: work.last.git, ok: true}
		spec.capture = work.last.capture()
	}
	printFiltered(liveOut(o.asJSON, stdout, stderr), work.filtered)
	printWhole(liveOut(o.asJSON, stdout, stderr), work.whole)
	report, dir, err := execute(ctx, env, spec, stdout, stderr)
	if err != nil {
		return err
	}
	work.last.record(ctx, env, report, dir.Path, stderr)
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

func printFiltered(w io.Writer, lines []filterLine) {
	for _, l := range lines {
		fmt.Fprintf(w, "filter   %s  %s\n", l.id, l.text)
	}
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
