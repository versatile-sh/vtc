package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func TestAStepGetsTheSameEmptyTMPDIRInEveryRun(t *testing.T) {
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: tmp\n        run: 'test -z \"$(ls -A \"$TMPDIR\")\" && echo \"$TMPDIR\" >> \"$PWD/tmpdirs.txt\" && touch \"$TMPDIR/left\" && test -z \"$FAIL\"'\n"
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"shinsoku.yml": yml})
	env := newEnv(t, dir)
	if r := cli(t, env, "run"); r.code != 0 {
		t.Fatalf("first run: %s%s", r.stdout, r.stderr)
	}
	failing := env
	failing.Environ = append(append([]string(nil), env.Environ...), "FAIL=1")
	failing.Registry = app.DefaultRegistry(failing.Environ)
	if r := cli(t, failing, "run", "--keep-tmp"); r.code == 0 {
		t.Fatalf("second run must fail: %s%s", r.stdout, r.stderr)
	}
	kept, _ := os.ReadFile(filepath.Join(dir, "tmpdirs.txt"))
	if _, err := os.Stat(filepath.Join(strings.Fields(string(kept))[1], "left")); err != nil {
		t.Fatalf("--keep-tmp must keep the failed step's TMPDIR: %v", err)
	}
	if r := cli(t, env, "run", "--serial"); r.code != 0 {
		t.Fatalf("third run must find the kept TMPDIR emptied: %s%s", r.stdout, r.stderr)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tmpdirs.txt"))
	if err != nil {
		t.Fatal(err)
	}
	paths := strings.Fields(string(data))
	if len(paths) != 3 || paths[0] != paths[1] || paths[1] != paths[2] {
		t.Fatalf("TMPDIR per run %q, want one path in every run", paths)
	}
	if !strings.HasPrefix(paths[0], env.Temp) || strings.HasPrefix(paths[0], dir) {
		t.Fatalf("TMPDIR %q must live under the system temp %s, outside the project", paths[0], env.Temp)
	}
}
