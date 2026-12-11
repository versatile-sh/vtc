package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

const tmpProbe = `package a

import (
	"os"
	"testing"
)

func TestTmpdir(t *testing.T) {
	if out := os.Getenv("TMPDIR_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(os.Getenv("TMPDIR")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
`

const tmpProject = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, shards: 1, flags: \"-count=1\"}\n"

func tmpRepo(t *testing.T) (string, app.Env, string, string) {
	t.Helper()
	inherited, out := t.TempDir(), filepath.Join(t.TempDir(), "tmpdir.txt")
	dir, _ := goModule(t, map[string]string{"a/a_test.go": tmpProbe, "shinsoku.yml": tmpProject})
	commitAll(t, dir, ".shinsoku/\n")
	return dir, newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "TMPDIR="+inherited, "TMPDIR_OUT="+out), inherited, out
}

func TestCIShardWithOneLaneKeepsTheTMPDIROfTheRunner(t *testing.T) {
	dir, env, inherited, out := tmpRepo(t)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0")
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != inherited {
		t.Fatalf("the shard saw TMPDIR %q, want the runner's %q", got, inherited)
	}
	if _, err := os.Stat(inherited); err != nil {
		t.Fatalf("the runner's TMPDIR was removed: %v", err)
	}
	shards := ciShardDirs(1)
	if ok := mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, shards...)...); !strings.Contains(ok.stdout, "PASS") {
		t.Fatalf("check:\n%s", ok.stdout)
	}
	_ = dir
}

func TestRunGivesEachStepItsOwnShortTMPDIR(t *testing.T) {
	_, env, inherited, out := tmpRepo(t)
	mustCLI(t, env, app.ExitOK, "run")
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) == inherited || !strings.HasPrefix(string(got), filepath.Join(env.Temp, "v")) {
		t.Fatalf("shinsoku run gave TMPDIR %q, want its own folder under v<uid>, not the runner's %q", got, inherited)
	}
}
