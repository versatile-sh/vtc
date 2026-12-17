package app

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/split/playwright"
	playwrightsplit "github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/port"
)

func keepTransforms(step port.Step, environ []string) port.Step {
	if !runsPlaywright(step) {
		return step
	}
	env := maps.Clone(step.Env)
	if env == nil {
		env = map[string]string{}
	}
	lookup := func(k string) bool {
		_, set := env[k]
		_, inherited := lookupEnv(environ, k)
		return set || inherited
	}
	for k, v := range playwright.TransformEnv(tempOf(environ), lookup) {
		env[k] = v
	}
	step.Env = env
	return step
}

type keeper interface {
	Keeps(ctx context.Context, req port.SplitRequest) error
}

func keeps(ctx context.Context, sp port.Splitter, req port.SplitRequest) bool {
	k, ok := sp.(keeper)
	return !ok || k.Keeps(ctx, req) == nil
}

func keepReporters(step port.Step, env Env) port.Step {
	if step.Splitter != playwrightsplit.Name {
		return step
	}
	if version, ok := playwright.InstalledVersion(filepath.Join(env.Dir, step.Dir)); !ok || !playwright.KeepsReporters(version) {
		return step
	}
	step.Run = slices.Clone(step.Run)
	for i, command := range step.Run {
		step.Run[i] = playwright.AddReportersInShell(command, func(name string) bool {
			_, set := step.Env[name]
			_, inherited := lookupEnv(env.Environ, name)
			return set || inherited
		})
	}
	return step
}

func runsPlaywright(step port.Step) bool {
	return step.Splitter == playwrightsplit.Name || slices.ContainsFunc(step.Run, func(c string) bool { return strings.Contains(c, "playwright test") })
}
