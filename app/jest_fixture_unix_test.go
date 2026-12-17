//go:build unix

package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

func passingJestProject(t *testing.T) (app.Env, string) {
	t.Helper()
	_, dir := jestProject(t)
	if err := os.Remove(filepath.Join(dir, "tests", "broken.test.js")); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir, "CI=true", "VTC_RESULT_CACHE=on")
	env.Exe = builtVtc(t)
	return env, dir
}

func writeJestFile(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantJestRuns(t *testing.T, env app.Env, what string, code, times int) {
	t.Helper()
	for i := range times {
		if r := cli(t, env, "jest", "run", "--shard", "1/1", "--level", "file"); r.code != code {
			t.Fatalf("run %d with %s ended %d, want %d\n%s%s", i+1, what, r.code, code, r.stdout, r.stderr)
		}
	}
}
