//go:build unix

package playwright_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestNpxPlaywrightRunsTheLocalBinWithoutStartingNpx(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "node_modules", ".bin")
	if err := os.MkdirAll(bin, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "playwright"), []byte("#!/bin/sh\necho local \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	npxDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(npxDir, "npx"), []byte("#!/bin/sh\necho npx \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "e2e")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	environ := []string{"PATH=" + npxDir + string(os.PathListSeparator) + "/usr/bin:/bin"}
	out, err := playwright.ExecEnv(environ).Run(context.Background(), dir, "npx", "playwright", "--version")
	if err != nil || strings.TrimSpace(string(out)) != "local --version" {
		t.Fatalf("run %q %v, want the local bin", out, err)
	}
	var log bytes.Buffer
	code, err := playwright.Execute(context.Background(), dir, environ, []string{"npx", "playwright", "test", "--reporter=json"}, &log)
	if err != nil || code != 0 || strings.TrimSpace(log.String()) != "local test --reporter=json" {
		t.Fatalf("execute %d %q %v, want the local bin", code, log.String(), err)
	}
	out, err = playwright.ExecEnv(environ).Run(context.Background(), t.TempDir(), "npx", "playwright", "--version")
	if err != nil || strings.TrimSpace(string(out)) != "npx playwright --version" {
		t.Fatalf("no local bin: %q %v, want npx", out, err)
	}
}

func TestRuntimeAsksTheNodeOnTheGivenPath(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\necho v24.0.0 x64\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	tests, err := playwright.New(playwright.ExecEnv([]string{"PATH=" + bin}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := tests.Runtime(context.Background(), t.TempDir())
	if err != nil || got != "v24.0.0 x64" {
		t.Fatalf("runtime %q %v, want the fake node's version", got, err)
	}
	if _, err := playwright.ExecEnv([]string{"PATH=" + bin}).Run(context.Background(), t.TempDir(), "sh", "-c", "true"); err == nil {
		t.Fatal("a program other than npx or node ran")
	}
}
