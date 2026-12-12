//go:build unix

package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

const trustedProject = "version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    steps:\n      - id: test\n        run: go test ./...\n        select: gotest\n        split: {by: gotest, local: shards, shards: 2, overhead: 1ms}\n"

type trustedRepo struct {
	dir string
	env app.Env
	log string
}

func newTrustedRepo(t *testing.T) trustedRepo {
	t.Helper()
	return trustedRepoAt(t, asIs)
}

func trustedRepoAt(t *testing.T, place func(*testing.T, string) string) trustedRepo {
	t.Helper()
	log := spawnLog(t)
	dir := place(t, goCacheRepo(t, trustedProject))
	env := goCacheEnv(t, dir)
	r := trustedRepo{dir: dir, env: env, log: log}
	if got := cli(t, env, "run"); got.code != app.ExitOK {
		t.Fatalf("first run: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	extra := filepath.Join(dir, "a", "extra.go")
	if err := os.WriteFile(extra, []byte("package a\n\nconst Extra = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := cli(t, env, "shadow"); got.code != app.ExitOK || !strings.Contains(got.stdout, "AGREE  test  selection narrowed") {
		t.Fatalf("shadow: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	cli(t, env, "run")
	return r
}

func (r trustedRepo) goStarts(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(r.log)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func (r trustedRepo) rerun(t *testing.T) (string, []string) {
	t.Helper()
	if err := os.Remove(r.log); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	got := cli(t, r.env, "run")
	if got.code != app.ExitOK {
		t.Fatalf("run: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	return got.stdout, r.goStarts(t)
}

func TestATrustedUnchangedRunGivesWhatGoTestGives(t *testing.T) {
	cases := map[string]struct {
		goflags string
		mutate  func(t *testing.T, r *trustedRepo, outside string)
	}{
		"a file outside the repository the test reads": {mutate: func(t *testing.T, r *trustedRepo, outside string) {
			t.Helper()
			writeFiles(t, filepath.Dir(outside), map[string]string{filepath.Base(outside): "bad"})
		}},
		"a terminal variable the test reads": {mutate: func(t *testing.T, r *trustedRepo, outside string) {
			t.Helper()
			r.env.Environ = append(slices.Clone(r.env.Environ), "TERM=dumb-parity")
			r.env.Registry = app.DefaultRegistry(r.env.Environ)
		}},
		"a terminal variable the test reads, with another package changed": {mutate: func(t *testing.T, r *trustedRepo, outside string) {
			t.Helper()
			appendTo(t, filepath.Join(r.dir, "a", "a.go"), "\nconst Changed = 1\n")
			r.env.Environ = append(slices.Clone(r.env.Environ), "TERM=dumb-parity")
			r.env.Registry = app.DefaultRegistry(r.env.Environ)
		}},
		"GOFLAGS asks for -count=1": {goflags: "GOFLAGS=-count=1", mutate: func(t *testing.T, r *trustedRepo, outside string) {
			t.Helper()
			writeFiles(t, filepath.Dir(outside), map[string]string{filepath.Base(outside): "bad"})
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			outside := filepath.Join(t.TempDir(), "fixture")
			writeFiles(t, filepath.Dir(outside), map[string]string{filepath.Base(outside): "ok"})
			t.Setenv("TERM", "xterm-parity")
			log := spawnLog(t)
			dir := t.TempDir()
			test := "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestReads(t *testing.T) {\n\tdata, err := os.ReadFile(" + strconv.Quote(outside) + ")\n\tif err != nil || string(data) != \"ok\" {\n\t\tt.Fatalf(\"fixture %q %v\", data, err)\n\t}\n}\n"
			writeFiles(t, dir, map[string]string{
				"go.mod": "module example.com/parity\n\ngo 1.21\n", "shinsoku.yml": trustedProject,
				"a/a.go": "package a\n", "a/a_test.go": test,
				"b/b.go": "package b\n", "b/b_test.go": "package b\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestB(t *testing.T) {\n\tif os.Getenv(\"TERM\") != \"xterm-parity\" {\n\t\tt.Fatal(os.Getenv(\"TERM\"))\n\t}\n}\n",
			})
			commitAll(t, dir, ".shinsoku/\n")
			env := goCacheEnv(t, dir)
			if c.goflags != "" {
				env.Environ = append(env.Environ, c.goflags)
				env.Registry = app.DefaultRegistry(env.Environ)
			}
			r := trustedRepo{dir: dir, env: env, log: log}
			if got := cli(t, env, "run"); got.code != app.ExitOK {
				t.Fatalf("first run: %d\n%s%s", got.code, got.stdout, got.stderr)
			}
			writeFiles(t, dir, map[string]string{"a/extra.go": "package a\n\nconst Extra = 1\n"})
			if got := cli(t, env, "shadow"); got.code != app.ExitOK {
				t.Fatalf("shadow: %d\n%s%s", got.code, got.stdout, got.stderr)
			}
			if err := os.Remove(filepath.Join(dir, "a", "extra.go")); err != nil {
				t.Fatal(err)
			}
			cli(t, env, "run")
			plainGoTest := func() ([]byte, error) {
				plain := exec.CommandContext(t.Context(), "go", "test", "./...")
				plain.Dir, plain.Env = dir, r.env.Environ
				return plain.CombinedOutput()
			}
			if out, err := plainGoTest(); err != nil {
				t.Fatalf("go test before the change: %v\n%s", err, out)
			}
			c.mutate(t, &r, outside)
			goOut, goErr := plainGoTest()
			got := cli(t, r.env, "run")
			if (goErr == nil) != (got.code == app.ExitOK) {
				t.Fatalf("go test ./... exits %v, shinsoku run %d: a trusted run must give what go test gives\n%s\n%s%s", goErr, got.code, goOut, got.stdout, got.stderr)
			}
		})
	}
}

func TestEachInputClassEndsTheTrustedSkip(t *testing.T) {
	cases := map[string]func(t *testing.T, r trustedRepo){
		"a go file of a package": func(t *testing.T, r trustedRepo) {
			t.Helper()
			appendTo(t, filepath.Join(r.dir, "a", "a.go"), "\nconst Mutated = 1\n")
		},
		"a test file": func(t *testing.T, r trustedRepo) {
			t.Helper()
			appendTo(t, filepath.Join(r.dir, "b", "b_test.go"), "\nfunc TestMutated(t *testing.T) {}\n")
		},
		"go.mod": func(t *testing.T, r trustedRepo) {
			t.Helper()
			appendTo(t, filepath.Join(r.dir, "go.mod"), "\n")
		},
		"a testdata file": func(t *testing.T, r trustedRepo) {
			t.Helper()
			writeFiles(t, r.dir, map[string]string{"a/testdata/in.txt": "x"})
		},
		"the configuration": func(t *testing.T, r trustedRepo) {
			t.Helper()
			appendTo(t, filepath.Join(r.dir, "shinsoku.yml"), "\n")
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTrustedRepo(t)
			mutate(t, r)
			out, starts := r.rerun(t)
			if strings.Contains(out, "NOTHING AFFECTED") || !slicesHasPrefix(starts, "test ") {
				t.Fatalf("changing %s must end the skip and run go test: %q\n%s", name, starts, out)
			}
		})
	}
}

func TestAChangedVariableNoTestReadsStillNarrowsTheRun(t *testing.T) {
	r := newTrustedRepo(t)
	appendTo(t, filepath.Join(r.dir, "a", "a.go"), "\nconst Changed = 1\n")
	r.env.Environ = append(slices.Clone(r.env.Environ), "GITHUB_RUN_ID=424242", "SHLVL=9")
	r.env.Registry = app.DefaultRegistry(r.env.Environ)
	_, starts := r.rerun(t)
	calls := strings.Join(starts, "\n")
	if !strings.Contains(calls, "example.com/gocache/a") || strings.Contains(calls, "example.com/gocache/b") {
		t.Fatalf("a variable no test reads must leave the run narrowed to package a: %q", starts)
	}
}

func TestAChangedBuildEnvironmentEndsTheTrustedSkip(t *testing.T) {
	r := newTrustedRepo(t)
	r.env.Environ = append(slices.Clone(r.env.Environ), "GOFLAGS=-tags=other")
	r.env.Registry = app.DefaultRegistry(r.env.Environ)
	out, starts := r.rerun(t)
	if strings.Contains(out, "NOTHING AFFECTED") || !slicesHasPrefix(starts, "test ") {
		t.Fatalf("a changed GOFLAGS must end the skip: %q\n%s", starts, out)
	}
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func slicesHasPrefix(list []string, prefix string) bool {
	for _, s := range list {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func TestAStepThatAsksForCountOneIsNeverSkippedOnAnUnchangedTree(t *testing.T) {
	log := spawnLog(t)
	project := strings.Replace(trustedProject, "run: go test ./...", "run: go test -count=1 ./...", 1)
	project = strings.Replace(project, "overhead: 1ms}", `overhead: 1ms, flags: "-count=1"}`, 1)
	dir := goCacheRepo(t, project)
	env := goCacheEnv(t, dir)
	r := trustedRepo{dir: dir, env: env, log: log}
	if got := cli(t, env, "run"); got.code != app.ExitOK {
		t.Fatalf("first run: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	extra := filepath.Join(dir, "a", "extra.go")
	if err := os.WriteFile(extra, []byte("package a\n\nconst Extra = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := cli(t, env, "shadow"); got.code != app.ExitOK {
		t.Fatalf("shadow: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	cli(t, env, "run")
	out, starts := r.rerun(t)
	if strings.Contains(out, "NOTHING AFFECTED") || !slicesHasPrefix(starts, "test ") {
		t.Fatalf("a step asking for fresh runs must run on an unchanged tree: %q\n%s", starts, out)
	}
}
