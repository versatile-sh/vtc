package playwright_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestPlaywrightEndToEnd(t *testing.T) {
	if testing.Short() || os.Getenv("VTC_PLAYWRIGHT_E2E") != "1" {
		t.Skip("VTC_PLAYWRIGHT_E2E is not 1: skipping the Playwright install")
	}
	dir := t.TempDir()
	copyProject(t, dir)
	install(t, dir)

	pw, err := playwright.New(playwright.ExecEnv(os.Environ()))
	if err != nil {
		t.Fatal(err)
	}
	listing, err := pw.List(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	times := playwright.Times{}
	for _, test := range listing.Tests {
		times[test.ID] = 10 * time.Millisecond
	}
	plan, err := pw.Plan(context.Background(), playwright.Options{Dir: dir, Count: 2, Level: playwright.LevelFile, Times: times, Overhead: &playwright.Overhead{}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != playwright.ModeList || len(plan.Tests) == 0 || len(plan.Shards) != 2 {
		t.Fatalf("plan mode %s tests %d shards %d", plan.Mode, len(plan.Tests), len(plan.Shards))
	}
	var reports [][]byte
	for _, shard := range plan.Shards {
		path := filepath.Join(dir, "shard.txt")
		cmd, err := plan.Select(shard.Index, path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(cmd, " "), "--test-list") {
			t.Fatalf("command %q", cmd)
		}
		out, err := playwright.ExecEnv(os.Environ()).Run(context.Background(), dir, cmd[0], cmd[1:]...)
		if err != nil {
			t.Fatalf("shard %d: %v\n%s", shard.Index, err, out)
		}
		reports = append(reports, out)
	}
	if err := plan.Check(reports); err != nil {
		t.Fatal(err)
	}
	var retried int
	for _, raw := range reports {
		rep, err := playwright.ReadReport(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rep.Results {
			if r.Outcome == playwright.OutcomeFlaky {
				retried++
			}
		}
	}
	if retried == 0 {
		t.Fatal("no flaky test")
	}
}

func copyProject(t *testing.T, dest string) {
	t.Helper()
	root := filepath.Join("testdata", "project")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func install(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "npm", "ci", "--no-fund", "--no-audit")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("npm ci: %v\n%s", err, out)
	}
}

func TestExecRejectsAMissingProgram(t *testing.T) {
	_, err := playwright.ExecEnv(os.Environ()).Run(t.Context(), t.TempDir(), "vtc-playwright-missing")
	if !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("program: %v", err)
	}
	_, err = playwright.ExecEnv(os.Environ()).Run(t.Context(), t.TempDir(), "npx", "--no-install", "vtc-playwright-missing")
	if err == nil || errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("npx: %v", err)
	}
}
