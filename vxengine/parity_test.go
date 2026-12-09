package vxengine_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/vxengine"
)

const parityBinary = "SHINSOKU_VXTEST_PARITY"

func vxtestBinary(t *testing.T) string {
	t.Helper()
	bin := os.Getenv(parityBinary)
	if bin != "" {
		return bin
	}
	if os.Getenv("SHINSOKU_SKIP_VXTEST_PARITY") != "" {
		t.Skip("SHINSOKU_SKIP_VXTEST_PARITY is set")
	}
	t.Fatal(parityBinary + " names no vxtest binary: set it to the path tools/vxtest.sh prints, or set SHINSOKU_SKIP_VXTEST_PARITY=1")
	return ""
}

func module(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module m\n\ngo 1.24\n"
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func suite() map[string]string {
	return map[string]string{
		"a/a.go":         "package a\n\nfunc V() int { return 1 }\n",
		"a/a_test.go":    "package a\n\nimport \"testing\"\n\nfunc TestPass(t *testing.T) { t.Log(\"hi\") }\n\nfunc TestSkip(t *testing.T) { t.Skip(\"later\") }\n\nfunc TestSub(t *testing.T) { t.Run(\"x\", func(t *testing.T) {}) }\n",
		"b/b.go":         "package b\n",
		"b/b_test.go":    "package b\n\nimport \"testing\"\n\nfunc TestFail(t *testing.T) { t.Fatal(\"no\") }\n\nfunc TestOK(t *testing.T) {}\n",
		"c/c.go":         "package c\n",
		"d/d_test.go":    "package d\n\nimport \"testing\"\n\nfunc TestPanic(t *testing.T) { panic(\"boom\") }\n",
		"e/e_test.go":    "package e\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(3) }\n\nfunc TestE(t *testing.T) {}\n",
		"x/v2/v_test.go": "package v2\n\nimport \"testing\"\n\nfunc TestV(t *testing.T) {}\n",
		"x/a/a.go":       "package a\n",
		"x/a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n",
	}
}

var pkgs = []string{"m/a", "m/b", "m/c", "m/d", "m/e", "m/x/a", "m/x/v2"}

var noise = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`[0-9]+\.[0-9]+s`), "Ns"},
	{regexp.MustCompile(`\(cached\)`), "Ns"},
	{regexp.MustCompile(`goroutine [0-9]+`), "goroutine N"},
	{regexp.MustCompile(`\+0x[0-9a-f]+`), ""},
	{regexp.MustCompile(`0x[0-9a-f]+`), "0xH"},
}

type outcome struct {
	code   int
	events []string
	stderr string
}

func events(t *testing.T, data []byte) []string {
	t.Helper()
	var out []string
	for line := range strings.Lines(string(data)) {
		var ev struct {
			Action, Package, Test, Output string
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("not a JSON event: %q", line)
		}
		text := ev.Output
		for _, n := range noise {
			text = n.re.ReplaceAllString(text, n.repl)
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%s", ev.Package, ev.Test, ev.Action, text))
	}
	slices.Sort(out)
	return out
}

func environ() []string {
	return append(os.Environ(), "GOFLAGS=")
}

func goTest(t *testing.T, dir string, words []string) outcome {
	t.Helper()
	var out, errs bytes.Buffer
	c := exec.CommandContext(t.Context(), "go", append([]string{"test"}, words...)...)
	c.Dir, c.Env, c.Stdout, c.Stderr = dir, environ(), &out, &errs
	return outcome{exitCode(t, c.Run()), events(t, out.Bytes()), errs.String()}
}

func exitCode(t *testing.T, err error) int {
	t.Helper()
	var e *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &e):
		return e.ExitCode()
	}
	t.Fatal(err)
	return 0
}

func engine(t *testing.T, bin, dir, cache string, words []string) (outcome, bool) {
	t.Helper()
	var out, errs bytes.Buffer
	fellBack := false
	fallback := func() int {
		fellBack = true
		c := exec.CommandContext(t.Context(), "go", append([]string{"test"}, words...)...)
		c.Dir, c.Env, c.Stdout, c.Stderr = dir, environ(), &out, &errs
		return exitCode(t, c.Run())
	}
	r := vxengine.Request{Binary: bin, Dir: dir, Args: words, Environ: environ(), Stdout: &out, Stderr: &errs, Cache: cache}
	code := vxengine.Run(t.Context(), r, fallback)
	return outcome{code, events(t, out.Bytes()), errs.String()}, fellBack
}

func TestTheEngineGivesGoTestsEventsStderrAndExitCodeOnEveryRun(t *testing.T) {
	bin := vxtestBinary(t)
	t.Setenv("GOFLAGS", "")
	dir := module(t, suite())
	cache := t.TempDir()
	for _, c := range []struct {
		flags  []string
		engine bool
	}{
		{[]string{"-json", "-count=1"}, true},
		{[]string{"-json", "-count=1", "-p", "1"}, true},
		{[]string{"-json", "-count=1", "-run", "^(TestPass|TestOK)$"}, true},
		{[]string{"-json", "-count=1", "-skip", "^TestFail$", "-short"}, true},
		{[]string{"-json", "-count=1", "-shuffle=7"}, true},
		{[]string{"-json"}, true},
		{[]string{"-json", "-count=1", "-cover"}, false},
	} {
		t.Run(strings.Join(c.flags, " "), func(t *testing.T) {
			words := slices.Concat(c.flags, pkgs)
			want := goTest(t, dir, words)
			for run := range 2 {
				got, fellBack := engine(t, bin, dir, cache, words)
				if fellBack == c.engine {
					t.Fatalf("run %d: fell back %v, want the engine %v", run, fellBack, c.engine)
				}
				if want.code != got.code || want.stderr != got.stderr || !slices.Equal(want.events, got.events) {
					t.Fatalf("run %d: exit %d against go test's %d, stderr %q against %q\ngot  %q\nwant %q", run, got.code, want.code,
						got.stderr, want.stderr, got.events, want.events)
				}
			}
		})
	}
}
