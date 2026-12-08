//go:build unix

package prebuilt_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/prebuilt"
)

func countingGo(t *testing.T) string {
	t.Helper()
	real, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "calls.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func calls(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return slices.DeleteFunc(strings.Split(strings.TrimSpace(string(data)), "\n"), func(s string) bool { return s == "" })
}

func compiles(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(l string) bool {
		verb, _, _ := strings.Cut(l, " ")
		return verb != "test" && verb != "build" && verb != "vet"
	})
}

func TestTheBuildCompilesEveryGroupOnceAndAShardRunsOnlyGoEnv(t *testing.T) {
	dir := module(t, suite)
	log := countingGo(t)
	out, _ := build(t, dir, "-count=1", suitePackages)
	if got := compiles(calls(t, log)); len(got) != 2 {
		t.Fatalf("the build ran %d go test -c, want one per group of distinct binary names (2): %q", len(got), got)
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	flags := []string{"-json", "-count=1"}
	run(t, dir, out, os.Environ(), suitePackages, flags)
	got := calls(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[0], "env -json ") || got[1] != "tool -n test2json" {
		t.Fatalf("a shard with a matching build must run one go env, to check it builds as the plan did, and find go's test2json, nothing else: %q", got)
	}
}

func TestAShardInAnotherCheckoutRunsGoTest(t *testing.T) {
	dir := module(t, suite)
	build(t, dir, "-count=1", []string{"m/a"})
	moved := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	flags := []string{"-json", "-count=1"}
	log := countingGo(t)
	same(t, goTest(t, moved, []string{"m/a"}, flags), run(t, moved, filepath.Join(moved, ".shinsoku", "build"), os.Environ(), []string{"m/a"}, flags))
	if got := compiles(calls(t, log)); !slices.Contains(got, "test -json -count=1 m/a") {
		t.Fatalf("a build made for %s must not run in %s: %q", dir, moved, got)
	}
}

func TestAShardRunsGoTestForABinaryThatChanged(t *testing.T) {
	dir := module(t, suite)
	out, _ := build(t, dir, "-count=1", []string{"m/a", "m/x/a"})
	m, err := prebuilt.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, filepath.FromSlash(m.Packages["m/a"].Binary)), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	flags := []string{"-json", "-count=1"}
	want := goTest(t, dir, []string{"m/a", "m/x/a"}, flags)
	log := countingGo(t)
	same(t, want, run(t, dir, out, os.Environ(), []string{"m/a", "m/x/a"}, flags))
	if got := compiles(calls(t, log)); !slices.Equal(got, []string{"test -json -count=1 m/a"}) {
		t.Fatalf("only the changed binary of m/a may run through go test: %q", got)
	}
}

func TestAShardRunsABinaryWhoseModeAnArtifactUploadDropped(t *testing.T) {
	dir := module(t, suite)
	out, _ := build(t, dir, "-count=1", []string{"m/a"})
	m, err := prebuilt.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(out, filepath.FromSlash(m.Packages["m/a"].Binary)), 0o644); err != nil {
		t.Fatal(err)
	}
	flags := []string{"-json", "-count=1"}
	want := goTest(t, dir, []string{"m/a"}, flags)
	log := countingGo(t)
	same(t, want, run(t, dir, out, os.Environ(), []string{"m/a"}, flags))
	if got := compiles(calls(t, log)); len(got) != 0 {
		t.Fatalf("a binary without its execute bit ran through go test: %q", got)
	}
}
