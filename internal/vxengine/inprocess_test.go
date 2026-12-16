package vxengine_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/versatile-sh/vtc/internal/vxengine"
)

type inProcessResult struct {
	code     int
	stdout   string
	stderr   string
	fellBack bool
}

func inProcess(t *testing.T, app func(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) int, words ...string) inProcessResult {
	t.Helper()
	t.Cleanup(vxengine.SetAppTest(app))
	var stdout, stderr bytes.Buffer
	got := inProcessResult{}
	r := vxengine.Request{InProcess: true, Dir: t.TempDir(), Args: words, Stdout: &stdout, Stderr: &stderr, Cache: t.TempDir(), Environ: []string{"PATH=" + os.Getenv("PATH")}}
	got.code = vxengine.Run(t.Context(), r, func() int {
		got.fellBack = true
		return 7
	})
	got.stdout, got.stderr = stdout.String(), stderr.String()
	return got
}

func inProcessEvents(pkgs ...string) string {
	var b strings.Builder
	for _, p := range pkgs {
		b.WriteString("{\"Action\":\"pass\",\"Package\":\"" + p + "\"}\n")
	}
	return b.String()
}

func TestAnInProcessPassKeepsTheOutputAndExitZero(t *testing.T) {
	got := inProcess(t, func(_ context.Context, _ string, _ []string, stdout, _ io.Writer) int {
		_, _ = io.WriteString(stdout, inProcessEvents("m/a", "m/b"))
		return 0
	}, "-json", "-count=1", "m/a", "m/b")
	if got.code != 0 || got.fellBack || got.stdout != inProcessEvents("m/a", "m/b") || got.stderr != "" {
		t.Fatalf("got %+v, want exit 0 with the events unchanged", got)
	}
}

func TestAnInProcessFailKeepsItsExitCodeAndStderr(t *testing.T) {
	got := inProcess(t, func(_ context.Context, _ string, _ []string, stdout, stderr io.Writer) int {
		_, _ = io.WriteString(stdout, "{\"Action\":\"fail\",\"Package\":\"m/a\"}\n")
		_, _ = io.WriteString(stderr, "warning\n")
		return 1
	}, "-json", "-count=1", "m/a")
	if got.code != 1 || got.fellBack || got.stderr != "warning\n" {
		t.Fatalf("got %+v, want exit 1 and vxtest's stderr", got)
	}
}

func TestAnInProcessRunWithNoResultForAPackageFailsAndNamesIt(t *testing.T) {
	got := inProcess(t, func(_ context.Context, _ string, _ []string, stdout, _ io.Writer) int {
		_, _ = io.WriteString(stdout, inProcessEvents("m/a"))
		return 0
	}, "-json", "-count=1", "m/a", "m/b")
	if got.code != 1 || !strings.Contains(got.stderr, "no result event for 1 of the requested packages: m/b") {
		t.Fatalf("got %+v, want exit 1 naming m/b", got)
	}
}

func TestAnInProcessPanicIsAFailureEvenAfterOutputWasWritten(t *testing.T) {
	got := inProcess(t, func(_ context.Context, _ string, _ []string, stdout, _ io.Writer) int {
		_, _ = io.WriteString(stdout, inProcessEvents("m/a"))
		panic("boom")
	}, "-json", "-count=1", "m/a", "m/b")
	if got.code == 0 || got.fellBack || !strings.Contains(got.stderr, "panic: boom") || !strings.Contains(got.stderr, "m/b") {
		t.Fatalf("got %+v, want a non-zero code, the panic and the missing package named", got)
	}
}

func TestAnInProcessPanicBeforeAnyOutputIsAFailureNotAFallbackSuccess(t *testing.T) {
	got := inProcess(t, func(context.Context, string, []string, io.Writer, io.Writer) int { panic("early") }, "-json", "-count=1", "m/a")
	if got.code == 0 || got.fellBack || !strings.Contains(got.stderr, "panic: early") {
		t.Fatalf("got %+v, want a non-zero code and the panic on stderr", got)
	}
}

func TestAnInProcessSetupFailureBeforeOutputRunsTheFallback(t *testing.T) {
	got := inProcess(t, func(_ context.Context, _ string, _ []string, _, stderr io.Writer) int {
		_, _ = io.WriteString(stderr, "vxtest: no module\n")
		return 2
	}, "-json", "-count=1", "m/a")
	if !got.fellBack || got.code != 7 || got.stderr != "" {
		t.Fatalf("got %+v, want the fallback only", got)
	}
}

func TestConcurrentWritersOfAnInProcessRunAreSafe(t *testing.T) {
	got := inProcess(t, func(_ context.Context, _ string, _ []string, stdout, stderr io.Writer) int {
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				for range 50 {
					_, _ = io.WriteString(stdout, inProcessEvents("m/p"+string(rune('a'+i))))
					_, _ = io.WriteString(stderr, "x\n")
				}
			})
		}
		wg.Wait()
		return 0
	}, "-json", "-count=1", "m/pa", "m/pb", "m/pc", "m/pd", "m/pe", "m/pf", "m/pg", "m/ph")
	if got.code != 0 || strings.Count(got.stdout, "\n") != 400 || strings.Count(got.stderr, "\n") != 400 {
		t.Fatalf("code %d, %d event lines, %d stderr lines, want 0, 400 and 400", got.code, strings.Count(got.stdout, "\n"), strings.Count(got.stderr, "\n"))
	}
}

func TestARealInProcessRunPassesAndFailsAsGoTestDoes(t *testing.T) {
	dir := module(t, suite())
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GOCACHE=" + t.TempDir(), "GOWORK=off", "GOTOOLCHAIN=local"}
	for _, c := range []struct {
		pkg  string
		code int
	}{{"m/a", 0}, {"m/b", 1}} {
		var stdout, stderr bytes.Buffer
		optIn := append([]string{vxengine.InProcessVar + "=on"}, environ...)
		r := vxengine.Request{InProcess: vxengine.InProcessAllowed(optIn), Dir: dir, Args: []string{"-json", "-count=1", c.pkg}, Environ: optIn, Stdout: &stdout, Stderr: &stderr, Cache: t.TempDir()}
		if runtime.GOOS == "windows" {
			if code := vxengine.Run(t.Context(), r, func() int { return 99 }); code != 99 || stdout.Len() != 0 {
				t.Fatalf("%s: code %d with stdout %q, want the go test fallback (99) and no engine output", c.pkg, code, stdout.String())
			}
			continue
		}
		if code := vxengine.Run(t.Context(), r, func() int { return 99 }); code != c.code {
			t.Fatalf("%s: code %d, want %d\nstdout %s\nstderr %s", c.pkg, code, c.code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "\"Package\":\""+c.pkg+"\"") {
			t.Fatalf("%s: no event for the package in %s", c.pkg, stdout.String())
		}
	}
}

type panickingWriter struct {
	on  string
	buf bytes.Buffer
}

func (w *panickingWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.on) {
		panic("injected in a writer")
	}
	return w.buf.Write(p)
}

func TestAPanicInAGoroutineOfTheRealEngineIsExitThreeAndNotACrash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine does not run on Windows")
	}
	dir := module(t, suite())
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GOCACHE=" + t.TempDir(), "GOWORK=off", "GOTOOLCHAIN=local"}
	stdout, stderr := &panickingWriter{on: "no test files"}, &bytes.Buffer{}
	r := vxengine.Request{InProcess: true, Dir: dir, Args: []string{"-json", "-count=1", "m/a", "m/c"}, Environ: environ, Stdout: stdout, Stderr: stderr, Cache: t.TempDir()}
	fellBack := false
	code := vxengine.Run(t.Context(), r, func() int {
		fellBack = true
		return 99
	})
	if code != 3 || fellBack || !strings.Contains(stderr.String(), "injected in a writer") || !strings.Contains(stderr.String(), "created by github.com/versatile-sh/vxc/test/") {
		t.Fatalf("code %d fellBack %v, want exit 3 and the panic of a goroutine vxc started on stderr\nstderr %s", code, fellBack, stderr.String())
	}
}

func TestTextOutputKeepsTheOrderOfBothStreamsAndDropsTheTimingsOfVxtest(t *testing.T) {
	t.Cleanup(vxengine.SetAppTest(func(_ context.Context, _ string, _ []string, stdout, stderr io.Writer) int {
		_, _ = io.WriteString(stderr, "# m/b\nb.go:3: broken\n")
		_, _ = io.WriteString(stdout, "ok  \tm/a\t0.1s\n")
		_, _ = io.WriteString(stderr, "late\nvxtest: 0.1s wall, 0.2s cpu: select 0.0s cpu\nno newline")
		_, _ = io.WriteString(stdout, "FAIL\tm/b [build failed]\n")
		return 1
	}))
	var log bytes.Buffer
	r := vxengine.Request{InProcess: true, Dir: t.TempDir(), Args: []string{"m/a", "m/b"}, Stdout: &log, Stderr: &log, Cache: t.TempDir(), Environ: []string{"PATH=" + os.Getenv("PATH")}}
	code := vxengine.Run(t.Context(), r, func() int { t.Error("go test ran"); return 7 })
	want := "# m/b\nb.go:3: broken\nok  \tm/a\t0.1s\nlate\nFAIL\tm/b [build failed]\nno newline"
	if code != 1 || log.String() != want {
		t.Fatalf("exit %d, log %q, want %q", code, log.String(), want)
	}
}
