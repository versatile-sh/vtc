package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/schema"
)

const isolatedProject = `version: 1
gates:
  check:
    steps:
      - id: write
        run: echo made > generated.txt && test -f tracked.txt && case "$(pwd)" in */shinsoku/worktrees/*/write) true;; *) false;; esac
        isolate: worktree
      - id: broken
        run: touch leftover.txt && false
        isolate: worktree
`

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	base := []string{"-C", dir, "-c", "user.email=shinsoku@example.com", "-c", "user.name=shinsoku", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}
	if out, err := exec.CommandContext(t.Context(), "git", append(base, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func commitAll(t *testing.T, dir, ignore string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(ignore), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")
}

func isolatedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{"shinsoku.yml": isolatedProject, "tracked.txt": "tracked\n", ".gitignore": ".shinsoku/\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func TestIsolatedStepsRunInAWorktreeOfHead(t *testing.T) {
	dir := isolatedRepo(t)
	r := cli(t, newEnv(t, dir), "run", "--json")
	if r.code != app.ExitFail {
		t.Fatalf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	rep := runReport(t, r)
	write, broken := rep.Steps[0], rep.Steps[1]
	if write.Status != schema.StatusPassed || write.Isolate != "worktree" || write.Worktree != "" {
		t.Fatalf("write %+v", write)
	}
	if _, err := os.Stat(filepath.Join(dir, "generated.txt")); !os.IsNotExist(err) {
		t.Fatal("an isolated step wrote into the project tree")
	}
	if _, err := os.Stat(filepath.Join(rep.Dir, "worktrees", "write")); !os.IsNotExist(err) {
		t.Fatal("the worktree of a passing step was kept")
	}
	if broken.Status != schema.StatusFailed || broken.Worktree == "" {
		t.Fatalf("broken %+v", broken)
	}
	if _, err := os.Stat(filepath.Join(broken.Worktree, "leftover.txt")); err != nil {
		t.Fatalf("the worktree of a failing step must be kept for inspection: %v", err)
	}
	log, err := os.ReadFile(filepath.Join(rep.Dir, broken.Log))
	if err != nil || !strings.Contains(string(log), "worktree kept for inspection at "+broken.Worktree) {
		t.Fatalf("log %q %v", log, err)
	}
}

func TestIsolationRefusesADirtyTreeUnlessAllowed(t *testing.T) {
	dir := isolatedRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused := cli(t, newEnv(t, dir), "run")
	if refused.code != app.ExitUsage || !strings.Contains(refused.stderr, "uncommitted changes") || !strings.Contains(refused.stderr, "--allow-dirty") {
		t.Fatalf("dirty tree: %d\n%s", refused.code, refused.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, ".shinsoku")); !os.IsNotExist(err) {
		t.Fatal("a run folder was created for a refused run")
	}
	allowed := cli(t, newEnv(t, dir), "run", "--allow-dirty", "--json")
	if rep := runReport(t, allowed); allowed.code != app.ExitFail || rep.Steps[0].Status != schema.StatusPassed {
		t.Fatalf("--allow-dirty: %d\n%s%s", allowed.code, allowed.stdout, allowed.stderr)
	}
}

func TestIsolationRefusesAProjectOutsideGit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte(isolatedProject), 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, newEnv(t, dir), "run")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, "needs a git repository") {
		t.Fatalf("%d\n%s", r.code, r.stderr)
	}
}
