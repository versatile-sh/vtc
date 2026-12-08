package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"time"

	"github.com/versatile-sh/shinsoku/core/affect"
	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/core/watchloop"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/watch"
)

var watchCommand = command{
	name: "watch", args: "[task...]",
	summary: "Run tasks, then rerun each one a file change reaches, until Ctrl-C.",
	about: "With no task, every task no other task needs is watched, which covers the whole check. A task is rerun with the\n" +
		"tasks it needs. A change while a task runs cancels that run and starts it again. A change of the configuration\n" +
		"or of go.mod, go.sum, go.work or go.work.sum is read at once; files git ignores and .shinsoku/ never count.\n" +
		"Ctrl-C stops the running tasks and exits 0.",
	options: []option{
		{[]string{"interval"}, "<duration>", "how often the tree is scanned for changes (default 500ms)"},
		{[]string{"debounce"}, "<duration>", "how long the tree must stay quiet before tasks rerun (default 200ms)"},
		gateOption,
		cwdOption,
	},
}

func watchCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	fs := flagSet(watchCommand)
	interval := fs.Duration("interval", watch.DefaultInterval, "")
	debounce := fs.Duration("debounce", watchloop.DefaultDebounce, "")
	name := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	tasks, err := parseArgs(watchCommand, fs, args)
	if err != nil {
		return err
	}
	if *interval <= 0 || *debounce <= 0 {
		return badUsage("--interval and --debounce must be above 0")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	out := &lockedWriter{w: stdout}
	load := func(ctx context.Context) (watchloop.Config, error) {
		return watchConfig(ctx, env, *name, tasks, *debounce)
	}
	if _, err := load(ctx); err != nil {
		return err
	}
	session := watch.Session{
		Watcher: watch.Poller{
			Root: env.Dir, Interval: *interval,
			Skip: func(dir string) bool { return dir == stateDir || path.Base(dir) == "node_modules" },
			Ticker: func(d time.Duration) (<-chan time.Time, func()) {
				t := time.NewTicker(d)
				return t.C, t.Stop
			},
		},
		Load: load,
		Run: func(ctx context.Context, task string) error {
			err := runCmd(ctx, env, []string{"--gate", *name, task}, out, out)
			if errors.Is(err, errFailed) {
				return errors.New("a step failed")
			}
			return err
		},
		Now: env.Now, After: time.After, Out: out,
	}
	fmt.Fprintln(out, "watching: Ctrl-C to stop")
	return session.Watch(ctx)
}

func watchConfig(ctx context.Context, env Env, name string, tasks []string, debounce time.Duration) (watchloop.Config, error) {
	cfg, err := loadConfig(env)
	if err != nil {
		return watchloop.Config{}, err
	}
	g, err := pickGate(cfg, name)
	if err != nil {
		return watchloop.Config{}, err
	}
	if len(tasks) == 0 {
		tasks = sinks(g)
	}
	closures := map[string][]string{}
	for _, t := range tasks {
		if err := knownTask(g, cfg, t, false); err != nil {
			return watchloop.Config{}, err
		}
		sub, err := plan.Select(g, []string{t})
		if err != nil {
			return watchloop.Config{}, err
		}
		closures[t] = ids(sub)
	}
	out := watchloop.Config{
		Tasks: tasks, Debounce: debounce, StateDir: stateDir, ConfigFiles: formatFiles(env),
		Select: func(paths []string) []string { return reached(ctx, env, g, closures, paths) },
	}
	if ig, ok := env.Registry.Repo.(interface {
		Ignored(ctx context.Context, dir string, paths []string) ([]string, error)
	}); ok {
		out.Ignored = func(paths []string) []string {
			found, err := ig.Ignored(ctx, env.Dir, paths)
			if err != nil {
				return nil
			}
			return found
		}
	}
	return out, nil
}

func sinks(g port.Gate) []string {
	needed := map[string]bool{}
	for _, s := range g.Steps {
		for _, n := range s.Needs {
			needed[n] = true
		}
	}
	var out []string
	for _, s := range g.Steps {
		if !needed[s.ID] {
			out = append(out, s.ID)
		}
	}
	return out
}

func reached(ctx context.Context, env Env, g port.Gate, closures map[string][]string, paths []string) []string {
	ask := func(step port.Step, changed []string) port.Selection {
		sel, ok := env.Registry.Selectors[step.Select.By]
		if !ok {
			return port.Selection{All: true, Reason: "unknown selector " + step.Select.By}
		}
		answer, err := sel.Select(ctx, port.SelectRequest{Step: step, Root: env.Dir, Changed: changed})
		if err != nil {
			return port.Selection{All: true, Reason: "the selector failed: " + err.Error()}
		}
		return answer
	}
	decisions, _, err := affect.Decide(g, port.Changes{Files: paths}, ask)
	if err != nil {
		var every []string
		for t := range closures {
			every = append(every, t)
		}
		return every
	}
	hit := map[string]bool{}
	for _, d := range decisions {
		hit[d.ID] = d.Decision == schema.DecisionAffected
	}
	var out []string
	for t, closure := range closures {
		if slices.ContainsFunc(closure, func(id string) bool { return hit[id] }) {
			out = append(out, t)
		}
	}
	return out
}
