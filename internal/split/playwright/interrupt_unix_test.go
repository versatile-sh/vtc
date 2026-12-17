//go:build unix

package playwright_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

const stoppedRun = "VTC_TEST_STOPPED_RUN"

const slowPlaywright = "#!/bin/sh\ntrap 'echo closed > closed; exit 130' INT\necho up > up\nwhile :; do sleep 0.05; done\n"

func waitFor(t *testing.T, path string) bool {
	t.Helper()
	for range 1000 {
		if _, err := os.Stat(path); err == nil {
			return true
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestAStoppedRunLetsPlaywrightCloseWhatItStarted(t *testing.T) {
	if dir := os.Getenv(stoppedRun); dir != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		_, _ = playwright.Execute(ctx, dir, os.Environ(), []string{"npx", "playwright", "test"}, io.Discard)
		return
	}
	signals := map[string]syscall.Signal{"INT": syscall.SIGINT, "TERM": syscall.SIGTERM}
	if runtime.GOOS == "linux" {
		signals["KILL"] = syscall.SIGKILL
	}
	for name, sig := range signals {
		t.Run(name, func(t *testing.T) {
			dir, bin := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "npx"), []byte(slowPlaywright), 0o700); err != nil {
				t.Fatal(err)
			}
			run := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAStoppedRunLetsPlaywrightCloseWhatItStarted$")
			run.Env = append(os.Environ(), stoppedRun+"="+dir, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if err := run.Start(); err != nil {
				t.Fatal(err)
			}
			if !waitFor(t, filepath.Join(dir, "up")) {
				t.Fatal("Playwright did not start")
			}
			if err := run.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			_ = run.Wait()
			if !waitFor(t, filepath.Join(dir, "closed")) {
				t.Fatalf("SIG%s ended the run and Playwright never closed its browsers and its server", name)
			}
		})
	}
}
