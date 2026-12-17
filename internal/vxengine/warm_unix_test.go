//go:build !windows

package vxengine_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/vxengine"
)

func modeOf(t *testing.T, environ []string, words ...string) string {
	t.Helper()
	args, ok := vxengine.Args(vxengine.Request{Binary: "/bin/vxtest", Dir: "/m", Args: words, Environ: environ, Cache: "/c"})
	at := slices.Index(args, "-build")
	if !ok || at < 0 {
		t.Fatalf("args %q (%v)", args, ok)
	}
	return args[at+1]
}

func TestAFreshCIMachineBuildsThroughGoUntilTheScheduledBuildFilledItsFolder(t *testing.T) {
	f, cache := newFake(t), t.TempDir()
	home := []string{"PATH=" + os.Getenv("PATH"), "GOCACHE=" + cache, "FAKE_ARGS=" + f.args, "FAKE_CODE=0", "FAKE_OUT=ok  \tm/a\t0.1s"}
	ci := append(slices.Clone(home), "CI=true")
	scheduled := func(environ []string, words ...string) {
		t.Helper()
		var out bytes.Buffer
		r := vxengine.Request{Binary: f.bin, Dir: t.TempDir(), Args: words, Environ: environ, Stdout: &out, Stderr: &out, Cache: "/c"}
		if code := vxengine.Run(t.Context(), r, func() int { return 9 }); code != 0 {
			t.Fatalf("code %d: %s", code, out.String())
		}
	}
	check := func(when, want string, environ []string, words ...string) {
		t.Helper()
		if got := modeOf(t, environ, words...); got != want {
			t.Errorf("%s: build mode %s, want %s", when, got, want)
		}
	}
	check("fresh CI machine", "go", ci, "m/a")
	check("fresh machine that stays", "scheduled", home, "m/a")
	check("CI=false", "scheduled", append(slices.Clone(home), "CI=false"), "m/a")
	check("the variable wins", "scheduled", append(slices.Clone(ci), vxengine.BuildVar+"=scheduled"), "m/a")

	scheduled(home, "./...")
	check("a run that compiled nothing into the folder", "go", ci, "m/a")
	if err := os.MkdirAll(filepath.Join(cache, "vxtest", "obj"), 0o750); err != nil {
		t.Fatal(err)
	}
	scheduled(ci, "./...")
	check("a run through go", "go", ci, "m/a")
	scheduled(home, "./...")
	check("filled folder", "scheduled", ci, "m/a", "-count=1")
	check("filled without -race", "go", ci, "-race", "m/a")
	check("filled without the tag", "go", ci, "-tags", "x", "m/a")
	scheduled(home, "-tags=x", "./...")
	check("filled with the tag", "scheduled", ci, "-tags", "x", "m/a")
	if err := os.RemoveAll(filepath.Join(cache, "vxtest", "obj")); err != nil {
		t.Fatal(err)
	}
	check("the packages are gone", "go", ci, "m/a")
}
