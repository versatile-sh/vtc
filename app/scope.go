package app

import (
	"context"
	"strings"
)

// runScope says whether a run narrows to what a change reaches or runs everything, and why it runs everything.
type runScope struct {
	all bool
	why string
}

// changedScope decides the default run mode: narrowed to the change, or everything with the reason printed.
func changedScope(ctx context.Context, env Env, all bool) runScope {
	if all {
		return runScope{all: true, why: "--all"}
	}
	name, err := defaultBase(ctx, env)
	if err != nil {
		return runScope{all: true, why: "no base revision: the default branch is unknown (fix: pass --base <rev>)"}
	}
	if why := fullRunEvent(env, name); why != "" {
		return runScope{all: true, why: why}
	}
	return runScope{}
}

func fullRunEvent(env Env, defaultBranch string) string {
	branch := strings.TrimPrefix(defaultBranch, "origin/")
	if event, _ := env.lookup("GITHUB_EVENT_NAME"); event == "schedule" {
		return "a scheduled run"
	} else if event == "push" {
		if ref, _ := env.lookup("GITHUB_REF"); ref == "refs/heads/"+branch {
			return "a push to the default branch"
		}
	}
	if source, _ := env.lookup("CI_PIPELINE_SOURCE"); source == "schedule" {
		return "a scheduled run"
	}
	if def, ok := env.lookup("CI_DEFAULT_BRANCH"); ok && def != "" {
		if cur, _ := env.lookup("CI_COMMIT_BRANCH"); cur == def {
			return "a push to the default branch"
		}
	}
	return ""
}
