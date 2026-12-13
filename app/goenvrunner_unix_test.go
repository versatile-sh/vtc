//go:build unix

package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	gotestselect "github.com/versatile-sh/vtc/internal/selector/gotest"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
)

func TestGoEnvQueriesAreAnsweredFromOneGoEnvJSON(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	root := fakeToolchain(t, "go1.27.3", counter)
	env := shimEnv(t, filepath.Join(root, "bin"))
	cli := goCLI{cli: gotestsplit.CLI{Environ: env.Environ}, cache: env.Cache}
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"env", "GOVERSION"}, "go1.27.3\n"},
		{[]string{"env", "-json", "GOVERSION"}, "{\n\t\"GOVERSION\": \"go1.27.3\"\n}\n"},
		{[]string{"env", "GOVERSION"}, "go1.27.3\n"},
	}
	for _, c := range cases {
		out, err := cli.Run(t.Context(), env.Dir, "go", c.args...)
		if err != nil {
			t.Fatalf("go %v: %v", c.args, err)
		}
		if string(out) != c.want {
			t.Fatalf("go %v printed %q, want %q", c.args, out, c.want)
		}
	}
	if n := runsOf(t, counter); n != 1 {
		t.Fatalf("three go env queries started go %d times, want once to fill the cache", n)
	}
	with, ok := cli.WithEnv(map[string]string{"GOFLAGS": "-mod=mod"}).(goCLI)
	if !ok {
		t.Fatal("WithEnv dropped the go env answers")
	}
	if _, err := with.Run(t.Context(), env.Dir, "go", "env", "GOVERSION"); err != nil {
		t.Fatal(err)
	}
	if n := runsOf(t, counter); n != 2 {
		t.Fatalf("another step env must ask go again under its own key: go ran %d times, want 2", n)
	}
}

func TestGoEnvQueriesGoCannotAnswerFromTheCacheStillRunGo(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	root := fakeToolchain(t, "go1.27.3", counter)
	env := shimEnv(t, filepath.Join(root, "bin"))
	cli := goCLI{cli: gotestsplit.CLI{Environ: env.Environ}, cache: env.Cache}
	for _, args := range [][]string{{"env", "GOVERSION"}, {"env", "GOGCCFLAGS"}, {"env", "NOT_A_GO_VAR"}, {"env", "-changed", "GOVERSION"}, {"env", "-json"}} {
		if _, err := cli.Run(t.Context(), env.Dir, "go", args...); err != nil {
			t.Fatalf("go %v: %v", args, err)
		}
	}
	if n := runsOf(t, counter); n != 5 {
		t.Fatalf("go ran %d times, want 5: one to fill the cache and one for each query the cache cannot answer", n)
	}
}

func TestAnUncacheableToolchainAsksGoEnvAsItWasAsked(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	root := fakeToolchain(t, "go1.27.3", counter)
	shims := t.TempDir()
	shim := "#!/bin/sh\nexec '" + filepath.Join(root, "bin", "go") + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shims, "go"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	env := shimEnv(t, shims)
	cli := goCLI{cli: gotestsplit.CLI{Environ: env.Environ}, cache: env.Cache}
	for _, ctx := range []context.Context{t.Context(), withGoEnvMemo(t.Context())} {
		if _, ok := cli.answer(ctx, env.Dir, "go", []string{"env", "GOVERSION"}); ok {
			t.Fatal("a shim toolchain cannot be cached, so go env GOVERSION must run as asked, never as a full go env -json")
		}
	}
	if n := runsOf(t, counter); n != 0 {
		t.Fatalf("declining started go %d times", n)
	}
}

func TestAGoEnvConfigWrittenDuringTheRunIsSeenByTheNextQuery(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	root := fakeToolchain(t, "go1.27.3", counter)
	env := shimEnv(t, filepath.Join(root, "bin"))
	cli := goCLI{cli: gotestsplit.CLI{Environ: env.Environ}, cache: env.Cache}
	ctx := withGoEnvMemo(t.Context())
	if _, err := goEnvOutput(ctx, env, nil); err != nil {
		t.Fatal(err)
	}
	home, _ := lookupEnv(env.Environ, "HOME")
	config := userGoEnv(map[string]string{"HOME": home})
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("GOFLAGS=-coverprofile=c.out\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := cli.answer(ctx, env.Dir, "go", []string{"env", "GOVERSION"}); !ok {
		t.Fatal("a cacheable toolchain answers")
	}
	if n := runsOf(t, counter); n != 2 {
		t.Fatalf("go ran %d times, want 2: a step that ran go env -w changed the answer, so the run memo must not serve it", n)
	}
}

func TestTheDefaultRegistryAnswersGoEnvFromTheCache(t *testing.T) {
	base := DefaultRegistry(nil)
	r := base.withGoCLI(t.TempDir())
	if _, ok := r.Commands.(goCLI); !ok {
		t.Fatalf("Commands is %T", r.Commands)
	}
	if s := r.Splitters[gotestsplit.Name].(gotestsplit.Splitter); !isGoCLI(s.Runner) {
		t.Fatalf("the gotest splitter runs %T", s.Runner)
	}
	if s := r.Selectors[gotestselect.Name].(gotestselect.Selector); !isGoCLI(s.Runner) {
		t.Fatalf("the gotest selector runs %T", s.Runner)
	}
	if s := base.Splitters[gotestsplit.Name].(gotestsplit.Splitter); isGoCLI(s.Runner) {
		t.Fatal("wrapping changed the splitters of the registry it was given")
	}
}

func isGoCLI(r any) bool {
	_, ok := r.(goCLI)
	return ok
}

func TestAnArchitectureLevelVariableTheJSONOmitsIsAnsweredEmptyFromTheCache(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	root := fakeToolchain(t, "go1.27.3", counter)
	env := shimEnv(t, filepath.Join(root, "bin"))
	cli := goCLI{cli: gotestsplit.CLI{Environ: env.Environ}, cache: env.Cache}
	out, err := cli.Run(t.Context(), env.Dir, "go", "env", "GOVERSION", "GOARM", "GOMIPS", "GORISCV64")
	if err != nil {
		t.Fatal(err)
	}
	if want := "go1.27.3\n\n\n\n"; string(out) != want {
		t.Fatalf("printed %q, want %q: go env prints an empty line for a level of another architecture", out, want)
	}
	if n := runsOf(t, counter); n != 1 {
		t.Fatalf("go ran %d times, want once to fill the cache", n)
	}
}
