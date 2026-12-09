package app_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
)

func learnHook(t *testing.T, env *app.Env) {
	t.Helper()
	env.Learn = func(ctx context.Context, dir, gate, step string) {
		var out, errOut bytes.Buffer
		if code := app.Run(ctx, *env, []string{"learn-impact", dir, gate, step}, &out, &errOut); code != app.ExitOK {
			t.Errorf("learn-impact: %d\n%s%s", code, out.String(), errOut.String())
		}
	}
}

func TestAWholePassLearnsTheImpactMapAndALearnedBodyEditStaysCaught(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, impactModule)
	git(t, dir, "init", "-q", "-b", "main")
	commitChange(t, dir, "init")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	learnHook(t, &env)
	mapPath := filepath.Join(dir, ".shinsoku", "impact", "check-test.json")

	if first := lastPassCLI(t, env); first.code != app.ExitOK {
		t.Fatalf("first run: %d\n%s", first.code, first.out)
	}
	if _, err := os.Stat(mapPath); err != nil {
		t.Fatalf("a whole pass must learn the impact map: %v", err)
	}
	if _, err := os.Stat(mapPath + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("the learn lock must be released: %v", err)
	}
	if sh := cli(t, env, "shadow", "--since", "main"); sh.code != app.ExitOK {
		t.Fatalf("shadow: %d\n%s%s", sh.code, sh.stdout, sh.stderr)
	}

	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nfunc Hit() int { return 2 - 1 }\n"})
	narrowed := lastPassCLI(t, env)
	if got := runsOf(narrowed); narrowed.code != app.ExitOK || !commandHas(got, "example.com/im/a", "-run '^(TestHit)$'") {
		t.Fatalf("a learned body-only edit runs only the covering test: %d\n%s\n%s", narrowed.code, got, narrowed.out)
	}

	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nfunc Hit() int { return 5 }\n"})
	broken := lastPassCLI(t, env)
	if got := runsOf(broken); broken.code != app.ExitFail || !commandHas(got, "example.com/im/a", "-run '^(TestHit)$'") {
		t.Fatalf("a body edit that breaks a test must still fail the run: %d\n%s\n%s", broken.code, got, broken.out)
	}
}

func TestLearningIsSkippedWhileLockedOrWhenTheTreeMovedOnFromThePass(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, impactModule)
	git(t, dir, "init", "-q", "-b", "main")
	commitChange(t, dir, "init")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	mapPath := filepath.Join(dir, ".shinsoku", "impact", "check-test.json")
	if first := lastPassCLI(t, env); first.code != app.ExitOK {
		t.Fatalf("first run: %d\n%s", first.code, first.out)
	}

	if err := os.MkdirAll(filepath.Dir(mapPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mapPath+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := cli(t, env, "learn-impact", dir, "check", "test"); r.code != app.ExitOK {
		t.Fatalf("locked learn: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(mapPath); !os.IsNotExist(err) {
		t.Fatalf("a held lock must stop a second learner: %v", err)
	}
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(mapPath+".lock", old, old); err != nil {
		t.Fatal(err)
	}

	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nfunc Hit() int { return 2 - 1 }\n"})
	if r := cli(t, env, "learn-impact", dir, "check", "test"); r.code != app.ExitOK {
		t.Fatalf("moved learn: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(mapPath); !os.IsNotExist(err) {
		t.Fatalf("a map must never be learned on a tree other than the passed one: %v", err)
	}
	if _, err := os.Stat(mapPath + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("a stale lock is taken over and released: %v", err)
	}
}
