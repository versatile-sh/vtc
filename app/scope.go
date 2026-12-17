package app

import (
	"context"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/gitrepo"
)

type runScope struct {
	all bool
	why string
}

func changedScope(ctx context.Context, env Env, all bool) runScope {
	if all {
		return runScope{all: true, why: "--all"}
	}
	name, err := defaultBase(ctx, env)
	if err != nil {
		return runScope{all: true, why: "no base revision: the default branch is unknown (fix: pass --base <rev>)"}
	}
	if why := fullRunEvent(env, func() string { return name }); why != "" {
		return runScope{all: true, why: why}
	}
	return runScope{}
}

func nothingNewOnDefault(ctx context.Context, env Env, base string) string {
	branch, head := gitrepo.Branch(ctx, env.Dir), ""
	if branch == "" {
		if head = gitrepo.Detached(ctx, env.Dir); head == "" {
			return ""
		}
	} else if branch != strings.TrimPrefix(base, "origin/") || !env.inCI(base) {
		return ""
	}
	ch, err := env.Registry.Repo.Changes(ctx, env.Dir, base)
	if err != nil || ch.Unknown != "" || slices.ContainsFunc(ch.Files, func(f string) bool { return f != stateDir && !strings.HasPrefix(f, stateDir+"/") }) {
		return ""
	}
	switch head {
	case "":
		return "a CI run of " + branch + ", the default branch itself, and nothing changed"
	case ch.Base:
		return "HEAD is detached at a commit of " + base + " and nothing changed since"
	}
	return ""
}

func (env Env) inCI(defaultBranch string) bool {
	ci, _ := env.lookup("CI")
	return ci != "" && ci != "0" && !strings.EqualFold(ci, "false") || fullRunEvent(env, func() string { return defaultBranch }) != ""
}

func fullRunEvent(env Env, defaultBranch func() string) string {
	if event, _ := env.lookup("GITHUB_EVENT_NAME"); event == "schedule" {
		return "a scheduled run"
	} else if event == "push" {
		branch := strings.TrimPrefix(defaultBranch(), "origin/")
		if branch == "" {
			return "a push, and the default branch is unknown"
		}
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
