package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/gate-engine/core/compare"
	"github.com/versatile-sh/gate-engine/core/plan"
	"github.com/versatile-sh/gate-engine/core/sched"
	"github.com/versatile-sh/gate-engine/gatefile"
	"github.com/versatile-sh/gate-engine/port"
	textreport "github.com/versatile-sh/gate-engine/report/text"
	"github.com/versatile-sh/gate-engine/schema"
	"github.com/versatile-sh/gate-engine/store/fs"
)

const defaultGate = "check"

func (env Env) store() fs.Store {
	return fs.Store{Root: filepath.Join(env.Dir, ".gate", "runs")}
}

func loadConfig(env Env) (port.Config, error) {
	path := filepath.Join(env.Dir, gatefile.Name)
	data, err := os.ReadFile(path)
	if errors.Is(err, iofs.ErrNotExist) {
		return port.Config{}, fmt.Errorf("no %s in %s (fix: gate init)", gatefile.Name, env.Dir)
	}
	if err != nil {
		return port.Config{}, err
	}
	return gatefile.Parse(gatefile.Name, data)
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
		return port.Gate{}, badUsage("several gates and none is called check: name one of " + strings.Join(names, ", "))
	}
	return port.Gate{}, badUsage(fmt.Sprintf("no gate %q in %s: use one of %s", name, gatefile.Name, strings.Join(names, ", ")))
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

func planCmd(env Env, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("plan", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	positional, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	name, err := oneOptional(positional, "gate")
	if err != nil {
		return err
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, name)
	if err != nil {
		return err
	}
	return env.Registry.reporter(*asJSON).Plan(stdout, g.Name, plan.Waves(g))
}

func runCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("run", stderr)
	jobs := fs.Int("jobs", max(1, env.CPUs/2), "steps running at once")
	serial := fs.Bool("serial", false, "one step at a time in file order: the reference run")
	failFast := fs.Bool("fail-fast", false, "stop every other step at the first failure")
	only := fs.String("only", "", "comma-separated step ids to run, with the steps they need")
	label := fs.String("label", "", "text added to the run folder name")
	asJSON := fs.Bool("json", false, "print the report as JSON at the end; live lines go to stderr")
	executorName := fs.String("executor", "local", "where steps run: "+strings.Join(slices.Sorted(maps.Keys(env.Registry.Executors)), ", "))
	positional, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	name, err := oneOptional(positional, "gate")
	if err != nil {
		return err
	}
	if *jobs < 1 {
		return badUsage("--jobs must be at least 1")
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, name)
	if err != nil {
		return err
	}
	if g, err = plan.Select(g, splitList(*only)); err != nil {
		return err
	}
	executor, ok := env.Registry.Executors[*executorName]
	if !ok {
		return badUsage(fmt.Sprintf("unknown executor %q, known: %s", *executorName, strings.Join(slices.Sorted(maps.Keys(env.Registry.Executors)), ", ")))
	}
	mode := schema.ModeParallel
	if *serial {
		mode, *jobs = schema.ModeSerial, 1
	}
	report := schema.Report{Schema: schema.Version, Tool: "gate", Version: Version, Gate: g.Name, Label: *label, Mode: mode, Jobs: *jobs, FailFast: *failFast, HostCPUs: env.CPUs}
	head := "nogit"
	if git, ok := env.Registry.Repo.Head(ctx, env.Dir); ok {
		report.Git = &git
		head = git.Head
	}
	store := env.store()
	dir, err := store.Create(runName(env.Now(), head, mode, *label))
	if err != nil {
		return err
	}
	report.Name = dir.Name
	live := stdout
	if *asJSON {
		live = stderr
	}
	logOf := func(id string) string { return filepath.Join(dir.Path, "steps", id+".log") }
	shown := func(path string) string {
		if rel, err := filepath.Rel(env.Dir, path); err == nil {
			return rel
		}
		return path
	}
	fmt.Fprintf(live, "gate %s: %d steps, %s, run %s\n", g.Name, len(g.Steps), modeText(mode, *jobs), shown(dir.Path))
	s := sched.Scheduler{
		Now:      env.Now,
		Observer: textreport.Live{W: live, Log: func(id string) string { return shown(logOf(id)) }},
		Run: func(ctx context.Context, step port.Step) port.Outcome {
			return executor.Execute(ctx, port.Invocation{Step: step, Dir: filepath.Join(env.Dir, step.Dir), Log: logOf(step.ID), TmpDir: filepath.Join(dir.Path, "tmp", step.ID)})
		},
	}
	res := s.Execute(ctx, g, sched.Options{Jobs: *jobs, Serial: *serial, FailFast: *failFast})
	_ = os.Remove(filepath.Join(dir.Path, "tmp"))
	report.Start, report.WallMS, report.Status, report.Steps = res.Start.UTC(), res.Wall.Milliseconds(), res.Status, res.Steps
	for i := range report.Steps {
		if _, err := os.Stat(logOf(report.Steps[i].ID)); err == nil {
			report.Steps[i].Log = filepath.ToSlash(filepath.Join("steps", report.Steps[i].ID+".log"))
		}
	}
	if err := store.Save(dir, report); err != nil {
		return err
	}
	if *asJSON {
		if err := env.Registry.reporter(true).Run(stdout, dir, report); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(live, "%s in %s: gate report %s\n", strings.ToUpper(string(report.Status)), textDuration(res.Wall.Milliseconds()), dir.Name)
	}
	if !report.Passed() {
		return errFailed
	}
	return nil
}

func reportCmd(env Env, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("report", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	positional, err := parseFlags(fs, args)
	if err != nil {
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
	return env.Registry.reporter(*asJSON).Run(stdout, dir, r)
}

func compareCmd(env Env, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("compare", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	positional, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 2 {
		return badUsage("compare takes two runs: gate compare <runA> <runB>")
	}
	store := env.store()
	a, _, err := store.Load(positional[0])
	if err != nil {
		return err
	}
	b, _, err := store.Load(positional[1])
	if err != nil {
		return err
	}
	c := compare.Runs(a, b)
	if err := env.Registry.reporter(*asJSON).Compare(stdout, c); err != nil {
		return err
	}
	if !compare.Same(c) {
		return errFailed
	}
	return nil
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
