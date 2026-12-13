package app

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"time"

	gotestselect "github.com/versatile-sh/vtc/internal/selector/gotest"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
)

type goCLI struct {
	cli   gotestsplit.CLI
	cache string
	now   func() time.Time
	stamp func(string) (string, time.Time, bool)
	warm  *listWarm
}

func (c goCLI) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if out, ok := c.answer(ctx, dir, name, args); ok {
		return out, nil
	}
	if c.warm != nil && name == "go" && len(args) > 0 && args[0] == "list" {
		return c.warmList(ctx, dir, args)
	}
	return c.list(ctx, dir, name, args)
}

func (c goCLI) WithEnv(env map[string]string) gotest.Runner {
	inner := c.cli.WithEnv(env)
	if cli, ok := inner.(gotestsplit.CLI); ok {
		return goCLI{cli: cli, cache: c.cache, now: c.now, stamp: c.stamp, warm: c.warm}
	}
	return inner
}

func (c goCLI) answer(ctx context.Context, dir, name string, args []string) ([]byte, bool) {
	if name != "go" || len(args) < 2 || args[0] != "env" {
		return nil, false
	}
	names, asJSON := args[1:], args[1] == "-json"
	if asJSON {
		names = args[2:]
	}
	if len(names) == 0 {
		return nil, false
	}
	for _, n := range names {
		if _, perRun := perRunGoEnv[n]; perRun || n == "" || strings.HasPrefix(n, "-") {
			return nil, false
		}
	}
	env := Env{Dir: dir, Environ: c.cli.Environ, Cache: c.cache}
	if _, cacheable := goEnvKey(env, nil); !cacheable {
		return nil, false
	}
	out, err := goEnvOutput(context.WithValue(ctx, goEnvMemoKey{}, (*goEnvMemo)(nil)), env, nil)
	if err != nil {
		return nil, false
	}
	var vars map[string]string
	if json.Unmarshal(out, &vars) != nil {
		return nil, false
	}
	picked := make(map[string]string, len(names))
	var b strings.Builder
	for _, n := range names {
		v, ok := vars[n]
		if !ok && !archSpecificEnv(n) {
			return nil, false
		}
		picked[n] = v
		b.WriteString(v + "\n")
	}
	if !asJSON {
		return []byte(b.String()), true
	}
	data, err := json.MarshalIndent(picked, "", "\t")
	if err != nil {
		return nil, false
	}
	return append(data, '\n'), true
}

func (r Registry) withGoCLI(dir string) Registry {
	warm := newListWarm()
	wrap := func(run gotest.Runner) gotest.Runner {
		if c, ok := run.(gotestsplit.CLI); ok {
			return goCLI{cli: c, cache: dir, warm: warm}
		}
		return run
	}
	r.Commands = wrap(r.Commands)
	if s, ok := r.Splitters[gotestsplit.Name].(gotestsplit.Splitter); ok {
		r.Splitters = maps.Clone(r.Splitters)
		s.Runner = wrap(s.Runner)
		r.Splitters[gotestsplit.Name] = s
	}
	if s, ok := r.Selectors[gotestselect.Name].(gotestselect.Selector); ok {
		r.Selectors = maps.Clone(r.Selectors)
		s.Runner = wrap(s.Runner)
		r.Selectors[gotestselect.Name] = s
	}
	return r
}

func archSpecificEnv(name string) bool {
	for _, level := range archLevel {
		if level == name {
			return true
		}
	}
	return false
}
