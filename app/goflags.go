package app

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/versatile-sh/shinsoku/split/gotest"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

type cachedGoflags struct {
	inner gotest.Runner
	env   Env
	extra map[string]string
}

func (c cachedGoflags) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if name == "go" && dir == c.env.Dir && slices.Equal(args, []string{"env", "GOFLAGS"}) {
		if out, err := goEnvOutput(ctx, c.env, c.extra); err == nil {
			var vars map[string]string
			if json.Unmarshal(out, &vars) == nil {
				if v, ok := vars["GOFLAGS"]; ok {
					return []byte(v + "\n"), nil
				}
			}
		}
	}
	return c.inner.Run(ctx, dir, name, args...)
}

func (c cachedGoflags) WithEnv(extra map[string]string) gotest.Runner {
	inner := c.inner
	if e, ok := inner.(envRunner); ok {
		inner = e.WithEnv(extra)
	}
	merged := maps.Clone(c.extra)
	if merged == nil {
		merged = map[string]string{}
	}
	maps.Copy(merged, extra)
	return cachedGoflags{inner: inner, env: c.env, extra: merged}
}

func (env Env) withCachedGoflags() Env {
	sp, ok := env.Registry.Splitters[gotestsplit.Name].(gotestsplit.Splitter)
	if !ok {
		return env
	}
	cli, ok := sp.Runner.(gotestsplit.CLI)
	if !ok || !slices.Equal(cli.Environ, env.Environ) {
		return env
	}
	sp.Runner = cachedGoflags{inner: cli, env: env}
	env.Registry.Splitters = maps.Clone(env.Registry.Splitters)
	env.Registry.Splitters[gotestsplit.Name] = sp
	return env
}
