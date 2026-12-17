//go:build !windows

package vxengine_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/vxengine"
)

const shim = `#!/bin/sh
printf '%s\n' "$@" > "$FAKE_ARGS"
printf '%s' "$FAKE_OUT"
printf '%s' "$FAKE_ERR" >&2
[ -z "$FAKE_KILL" ] || kill -9 $$
exit "$FAKE_CODE"
`

type fake struct {
	bin, args string
}

func newFake(t *testing.T) fake {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "vxtest")
	if err := os.WriteFile(bin, []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	return fake{bin: bin, args: filepath.Join(dir, "args")}
}

type ran struct {
	code      int
	stdout    string
	stderr    string
	fellBack  bool
	engineRan bool
	args      []string
}

func (f fake) run(t *testing.T, words []string, code, out, errOut string) ran {
	t.Helper()
	return f.runWith(t, words, code, out, errOut, "")
}

func (f fake) runWith(t *testing.T, words []string, code, out, errOut, kill string) ran {
	t.Helper()
	var stdout, stderr bytes.Buffer
	got := ran{}
	r := vxengine.Request{Binary: f.bin, Dir: t.TempDir(), Args: words, Stdout: &stdout, Stderr: &stderr, Cache: "/c",
		Environ: []string{"PATH=" + os.Getenv("PATH"), "FAKE_ARGS=" + f.args, "FAKE_CODE=" + code, "FAKE_OUT=" + out, "FAKE_ERR=" + errOut, "FAKE_KILL=" + kill}}
	got.code = vxengine.Run(t.Context(), r, func() int {
		got.fellBack = true
		stdout.WriteString("go test output\n")
		return 7
	})
	got.stdout, got.stderr = stdout.String(), stderr.String()
	raw, err := os.ReadFile(f.args)
	switch {
	case err == nil:
		got.engineRan, got.args = true, strings.Fields(string(raw))
	case !errors.Is(err, os.ErrNotExist):
		t.Fatal(err)
	}
	return got
}

var shardWords = []string{"-json", "-count=1", "m/a", "m/b"}

func TestTheEnginePassesTheOutputAndExitCodeOfVxtestThroughUnchanged(t *testing.T) {
	f := newFake(t)
	events := "{\"Action\":\"start\",\"Package\":\"m/a\"}\n{\"Action\":\"fail\",\"Package\":\"m/a\"}\n{\"Action\":\"skip\",\"Package\":\"m/b\"}\n"
	got := f.run(t, shardWords, "1", events, "warning\n")
	want := []string{"-all", "-no-config", "-remote=", "-build", "scheduled", "-cache", "/c", "m/a", "m/b", "--", "-json", "-count=1"}
	if got.fellBack || got.code != 1 || got.stdout != events || got.stderr != "warning\n" || !slices.Equal(got.args, want) {
		t.Fatalf("got %+v, want vxtest's exit 1, its stdout and stderr byte for byte and the args %q", got, want)
	}
}

func TestASetupFailureOfVxtestRunsTheFallbackAndDropsItsStderr(t *testing.T) {
	got := newFake(t).run(t, shardWords, "2", "", "vxtest: no module\n")
	if !got.fellBack || got.code != 7 || got.stdout != "go test output\n" || got.stderr != "" {
		t.Fatalf("got %+v, want the fallback's output and exit code only", got)
	}
}

func TestAVxtestThatRefusesTheScheduledBuildRunsWithTheGoBuild(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "vxtest")
	events := "{\"Action\":\"pass\",\"Package\":\"m/a\"}\n{\"Action\":\"pass\",\"Package\":\"m/b\"}\n"
	script := "#!/bin/sh\ncase \"$*\" in *'-build scheduled'*) echo 'unknown -build' >&2; exit 2;; esac\nprintf '%s' '" + events + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	fellBack := false
	r := vxengine.Request{Binary: bin, Dir: dir, Args: shardWords, Stdout: &stdout, Stderr: &stderr, Cache: "/c", Environ: []string{"PATH=" + os.Getenv("PATH")}}
	code := vxengine.Run(t.Context(), r, func() int { fellBack = true; return 7 })
	if code != 0 || fellBack || stdout.String() != events || stderr.Len() != 0 {
		t.Fatalf("exit %d, go test %v, stdout %q, stderr %q; want the run of -build go alone", code, fellBack, stdout.String(), stderr.String())
	}
}

func TestAnExitTwoAfterEventsIsTheResult(t *testing.T) {
	got := newFake(t).run(t, shardWords, "2", "{\"Action\":\"start\"}\n", "")
	if got.fellBack || got.code != 2 {
		t.Fatalf("got %+v: once vxtest wrote an event its exit code stands", got)
	}
}

func TestAnUnsupportedWordRunsTheFallbackWithoutStartingVxtest(t *testing.T) {
	got := newFake(t).run(t, []string{"-json", "-count=1", "-cover", "m/a"}, "0", "", "")
	if !got.fellBack || got.engineRan || got.code != 7 {
		t.Fatalf("got %+v, want go test and no vxtest", got)
	}
}

func TestAMissingBinaryRunsTheFallback(t *testing.T) {
	var out bytes.Buffer
	called := false
	r := vxengine.Request{Binary: filepath.Join(t.TempDir(), "vxtest"), Dir: t.TempDir(), Args: shardWords, Stdout: &out, Stderr: &out, Cache: "/c"}
	if code := vxengine.Run(t.Context(), r, func() int { called = true; return 0 }); !called || code != 0 || out.Len() != 0 {
		t.Fatalf("code %d, fallback %v, output %q: a vanished vxtest must run go test", code, called, out.String())
	}
}

func TestFindTakesTheOverrideThenPath(t *testing.T) {
	f := newFake(t)
	path := "PATH=" + t.TempDir() + string(os.PathListSeparator) + filepath.Dir(f.bin)
	t.Setenv("PATH", t.TempDir())
	if got := vxengine.Find([]string{path}); got != f.bin {
		t.Fatalf("Find = %q, want vxtest on the environ's PATH %q", got, f.bin)
	}
	if got := vxengine.Find([]string{path, vxengine.Override + "=off"}); got != "" {
		t.Fatalf("Find = %q with %s=off, want none", got, vxengine.Override)
	}
	other := newFake(t)
	if got := vxengine.Find([]string{vxengine.Override + "=" + other.bin}); got != other.bin {
		t.Fatalf("Find = %q, want the override %q", got, other.bin)
	}
	t.Setenv("PATH", filepath.Dir(f.bin))
	if got := vxengine.Find([]string{"PATH=" + t.TempDir()}); got != "" {
		t.Fatalf("Find = %q with no vxtest on the environ's PATH, want none", got)
	}
	if got := vxengine.Find([]string{vxengine.Override + "=" + filepath.Join(t.TempDir(), "vxtest")}); got != "" {
		t.Fatalf("Find = %q for an override that names no file, want none", got)
	}
}

func TestTheEngineIsOnByDefaultAndGoOptsOut(t *testing.T) {
	f := newFake(t)
	cache := t.TempDir()
	if err := os.MkdirAll(vxengine.CacheDir([]string{"XDG_CACHE_HOME=" + cache}), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vxengine.CacheDir([]string{"XDG_CACHE_HOME=" + cache}), "entry"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	xdg := "XDG_CACHE_HOME=" + cache
	path := "PATH=" + filepath.Dir(f.bin)
	if !vxengine.Selected([]string{path, xdg}) {
		t.Fatalf("Selected is false with a vxtest on PATH and no %s, want the engine on by default", vxengine.EngineVar)
	}
	if !vxengine.Selected([]string{path, xdg, vxengine.EngineVar + "=vxtest"}) {
		t.Fatalf("Selected is false with %s=vxtest and a vxtest on PATH", vxengine.EngineVar)
	}
	if vxengine.Selected([]string{path, xdg, vxengine.EngineVar + "=go"}) {
		t.Fatalf("Selected is true with %s=go", vxengine.EngineVar)
	}
	if vxengine.Selected([]string{path, xdg, vxengine.Override + "=off"}) {
		t.Fatalf("Selected is true with %s=off", vxengine.Override)
	}
	if !vxengine.Selected([]string{"PATH=" + t.TempDir(), xdg}) {
		t.Fatal("Selected is false with no vxtest binary although the pinned vxc recovers goroutine panics")
	}
	if !vxengine.Selected([]string{"PATH=" + t.TempDir(), xdg, vxengine.InProcessVar + "=on"}) {
		t.Fatalf("Selected is false with no binary and %s=on", vxengine.InProcessVar)
	}
	if vxengine.Selected([]string{"PATH=" + t.TempDir(), xdg, vxengine.InProcessVar + "=on", vxengine.Override + "=off"}) {
		t.Fatalf("Selected is true with no binary and %s=off", vxengine.Override)
	}
}

const (
	passA = "{\"Action\":\"pass\",\"Package\":\"m/a\"}\n"
	passB = "{\"Action\":\"pass\",\"Package\":\"m/b\"}\n"
)

func TestAnExitZeroWithNoEventsFailsNamingEveryRequestedPackage(t *testing.T) {
	got := newFake(t).run(t, shardWords, "0", "", "")
	if got.fellBack || got.code != 1 || !strings.Contains(got.stderr, "m/a m/b") {
		t.Fatalf("got %+v, want exit 1, no fallback and both packages named", got)
	}
}

func TestAPackageWithoutAResultEventFailsTheStepNamingIt(t *testing.T) {
	got := newFake(t).run(t, shardWords, "0", passA, "")
	if got.fellBack || got.code != 1 || got.stdout != passA || !strings.Contains(got.stderr, ": m/b\n") || strings.Contains(got.stderr, "m/a") {
		t.Fatalf("got %+v, want exit 1, the events untouched and only m/b named", got)
	}
}

func TestACrashMidStreamFailsWithoutFallbackAndNamesTheUnfinishedPackages(t *testing.T) {
	got := newFake(t).runWith(t, shardWords, "0", passA, "", "1")
	if got.fellBack || got.code != 1 || got.stdout != passA || !strings.Contains(got.stderr, ": m/b\n") {
		t.Fatalf("got %+v, want exit 1, no fallback and m/b named", got)
	}
}

func TestEveryRequestedPackageWithAResultEventPasses(t *testing.T) {
	got := newFake(t).run(t, shardWords, "0", passA+passB, "")
	if got.fellBack || got.code != 0 || got.stderr != "" {
		t.Fatalf("got %+v, want a clean pass", got)
	}
}

func TestAPatternWordTurnsTheMissingPackageCheckOff(t *testing.T) {
	got := newFake(t).run(t, []string{"-json", "-count=1", "./..."}, "0", passA, "")
	if got.fellBack || got.code != 0 || got.stderr != "" {
		t.Fatalf("got %+v: a pattern cannot be mapped to packages", got)
	}
}

func TestAPassThatNamesNoPackageIsLeftToGoTestWhichFailsWithoutPackages(t *testing.T) {
	got := newFake(t).run(t, []string{"-json", "./..."}, "0", "", "vxtest: nothing to do\n")
	if !got.fellBack || got.code != 7 {
		t.Fatalf("got %+v, want the exit code of go test", got)
	}
}
