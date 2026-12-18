//go:build unix

package app_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

const emptyVitest = "import fs from 'node:fs'\nif (process.argv[2] === 'list') { fs.writeFileSync(process.argv.find((a) => a.startsWith('--json=')).slice(7), '[]') } else { console.log('RAN') }\n"

func TestACommitOfTheDefaultBranchCheckedOutWithoutABranchRunsEverything(t *testing.T) {
	for name, c := range map[string]struct {
		project func(t *testing.T) app.Env
		args    []string
		named   string
		want    string
	}{
		"jest run": {
			project: func(t *testing.T) app.Env {
				t.Helper()
				env, dir := twoPlainTests(t)
				commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n")
				return env
			},
			args: []string{"jest", "run", "--affected"}, named: "NO TEST RAN", want: "affected 2 of 2 test files: every test file runs: HEAD is detached at a commit of origin/main and nothing changed since",
		},
		"vitest run": {
			project: func(t *testing.T) app.Env {
				t.Helper()
				env, _ := vitestRepo(t, map[string]string{"node_modules/vitest/vitest.mjs": emptyVitest, ".gitignore": ".vtc\n", "src/a.ts": "export const a = 1\n"})
				return env
			},
			args: []string{"vitest", "run"}, named: "NOTHING AFFECTED", want: "scope    all: HEAD is detached at a commit of origin/main and nothing changed since",
		},
		"playwright plan": {
			project: playwrightSelectEnv,
			args:    []string{"playwright", "plan", "e2e", "--shards", "2"}, named: "changed  0 tests", want: "scope    all: HEAD is detached at a commit of origin/main and nothing changed since",
		},
		"run": {
			project: affectedRepo,
			args:    []string{"run", "--affected", "--force-selection"}, named: "NOTHING AFFECTED", want: "scope    all: HEAD is detached at a commit of origin/main and nothing changed since",
		},
		"plan": {
			project: affectedRepo,
			args:    []string{"plan", "test", "--shards", "2", "--affected", "--force-selection"}, named: "so no unit is planned", want: "every package of task test: HEAD is detached at a commit of origin/main and nothing changed since",
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := c.project(t)
			git(t, env.Dir, "branch", "-M", "main")
			git(t, env.Dir, "update-ref", "refs/remotes/origin/main", "main")
			git(t, env.Dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
			git(t, env.Dir, "checkout", "-q", "-b", "fresh")
			if r := cli(t, env, c.args...); r.code != app.ExitOK || !strings.Contains(r.stdout, c.named) {
				t.Fatalf("a new branch without a change: want %q, got %d\n%s%s", c.named, r.code, r.stdout, r.stderr)
			}
			git(t, env.Dir, "checkout", "-q", "--detach")
			if r := cli(t, env, c.args...); r.code != app.ExitOK || !strings.Contains(r.stdout, c.want) {
				t.Fatalf("detached: want %q, got %d\n%s%s", c.want, r.code, r.stdout, r.stderr)
			}
			git(t, env.Dir, "commit", "-q", "--allow-empty", "-m", "ahead")
			git(t, env.Dir, "update-ref", "refs/remotes/origin/main", "HEAD")
			git(t, env.Dir, "checkout", "-q", "--detach", "HEAD~1")
			if r := cli(t, env, c.args...); r.code != app.ExitOK || !strings.Contains(r.stdout, c.want) {
				t.Fatalf("detached behind origin/main: want %q, got %d\n%s%s", c.want, r.code, r.stdout, r.stderr)
			}
			git(t, env.Dir, "update-ref", "refs/remotes/origin/main", "main")
			git(t, env.Dir, "checkout", "-q", "--detach", "HEAD@{1}")
			if r := cli(t, env, c.args...); r.code != app.ExitOK || strings.Contains(r.stdout, "HEAD is detached") {
				t.Fatalf("detached one commit after main: %d\n%s%s", r.code, r.stdout, r.stderr)
			}
		})
	}
}

func affectedRepo(t *testing.T) app.Env {
	t.Helper()
	dir := changeRepo(t, false)
	if err := os.WriteFile(filepath.Join(dir, "vtc.yml"), []byte(affectedProject), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "commit", "-q", "-am", "select")
	return newEnv(t, dir, "CI=")
}

func TestACIRunOfTheDefaultBranchItselfRunsEverythingAndAnotherMachineDoesNot(t *testing.T) {
	const why = "a CI run of main, the default branch itself, and nothing changed"
	push := []string{"GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=push", "GITHUB_REF=refs/heads/main", "GITHUB_REF_NAME=main"}
	gitlab := []string{"GITLAB_CI=true", "CI_PIPELINE_SOURCE=push", "CI_COMMIT_BRANCH=main", "CI_DEFAULT_BRANCH=main"}
	for name, c := range map[string]struct {
		project func(t *testing.T) app.Env
		args    []string
		none    string
		want    string
		pushed  string
	}{
		"vitest run": {
			project: func(t *testing.T) app.Env {
				t.Helper()
				env, _ := vitestRepo(t, map[string]string{"node_modules/vitest/vitest.mjs": emptyVitest, ".gitignore": ".vtc\n", "src/a.ts": "export const a = 1\n"})
				return env
			},
			args: []string{"vitest", "run"}, none: "NOTHING AFFECTED", want: "scope    all: " + why, pushed: "scope    all: a push to the default branch",
		},
		"playwright plan": {
			project: playwrightSelectEnv,
			args:    []string{"playwright", "plan", "e2e", "--shards", "2"}, none: "changed  0 tests", want: "scope    all: " + why, pushed: "scope    all: a push to the default branch",
		},
		"run": {
			project: affectedRepo,
			args:    []string{"run", "--affected", "--force-selection"}, none: "NOTHING AFFECTED", want: "scope    all: " + why, pushed: "scope    all: " + why,
		},
		"plan": {
			project: affectedRepo,
			args:    []string{"plan", "test", "--shards", "2", "--affected", "--force-selection"}, none: "so no unit is planned", want: "every package of task test: " + why, pushed: "every package of task test: " + why,
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := c.project(t)
			git(t, env.Dir, "branch", "-M", "main")
			git(t, env.Dir, "update-ref", "refs/remotes/origin/main", "main")
			git(t, env.Dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
			expect := func(when, want string, environ ...string) {
				t.Helper()
				in := env
				in.Environ = append(slices.Clone(env.Environ), environ...)
				if r := cli(t, in, c.args...); r.code != app.ExitOK || !strings.Contains(r.stdout, want) {
					t.Errorf("%s: want %q, got %d\n%s%s", when, want, r.code, r.stdout, r.stderr)
				}
			}
			expect("main on a developer's machine", c.none)
			expect("CI=false", c.none, "CI=false")
			expect("CI=true", c.want, "CI=true")
			expect("CI=1", c.want, "CI=1")
			expect("a GitHub push to main", c.pushed, append(push, "CI=true")...)
			expect("a GitHub push to main without CI", c.pushed, push...)
			expect("a GitLab push to main", c.pushed, gitlab...)
			git(t, env.Dir, "checkout", "-q", "-b", "fresh")
			expect("a new branch in CI", c.none, "CI=true")
		})
	}
}
