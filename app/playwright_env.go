package app

import (
	"maps"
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

func runsPlaywright(step port.Step) bool {
	return step.Splitter == playwrightsplit.Name || slices.ContainsFunc(step.Run, func(c string) bool { return strings.Contains(c, "playwright test") })
}
