package vxengine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/vxengine"
)

func module(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("these tests run the go command: %v", err)
	}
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

func goTest(t *testing.T, dir string, words []string) outcome {
	t.Helper()
	c := exec.CommandContext(t.Context(), "go", append([]string{"test"}, words...)...)
	c.Dir = dir
	out, err := c.Output()
	return outcome{exitCode(t, err), events(t, out)}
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

func engine(t *testing.T, dir, cache string, words []string) (outcome, bool) {
	t.Helper()
	var out, errs bytes.Buffer
	fellBack := false
	fallback := func() int {
		fellBack = true
		c := exec.CommandContext(t.Context(), "go", append([]string{"test"}, words...)...)
		c.Dir, c.Stdout, c.Stderr = dir, &out, &errs
		return exitCode(t, c.Run())
	}
	r := vxengine.Request{Dir: dir, Args: words, Environ: os.Environ(), Shared: true, Stdout: &out, Stderr: &errs, Cache: cache}
	code := vxengine.Run(context.Background(), r, fallback)
	return outcome{code, events(t, out.Bytes())}, fellBack
}

func same(t *testing.T, want, got outcome) {
	t.Helper()
	if want.code != got.code || !slices.Equal(want.events, got.events) {
		t.Fatalf("exit %d against go test's %d\ngot  %q\nwant %q", got.code, want.code, got.events, want.events)
	}
}

func TestTheEngineGivesGoTestsEventsAndExitCodeOnEveryRun(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	dir := module(t, suite())
	cache := t.TempDir()
	for _, flags := range [][]string{
		{"-json", "-count=1"},
		{"-json", "-count=1", "-p", "1"},
		{"-json", "-count=1", "-run", "^(TestPass|TestOK)$"},
		{"-json", "-count=1", "-skip", "^TestFail$", "-short"},
		{"-json", "-count=1", "-shuffle=7"},
		{"-json", "-count=1", "-cover"},
		{"-json"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			words := slices.Concat(flags, pkgs)
			want := goTest(t, dir, words)
			for range 2 {
				got, _ := engine(t, dir, cache, words)
				same(t, want, got)
			}
		})
	}
}

func TestTheEngineRunsOnlyWhatItCanRunAsGoTestWould(t *testing.T) {
	r := vxengine.Request{Dir: "/m", Environ: os.Environ(), Shared: true, Cache: "/c"}
	for _, c := range []struct {
		words []string
		ok    bool
	}{
		{[]string{"-json", "-count=1", "-race", "-timeout", "75m", "m/a"}, true},
		{[]string{"-json", "-run", "^T$", "-tags=x", "m/a", "m/b"}, true},
		{[]string{"-count=1", "m/a"}, false},
		{[]string{"-json", "-count=2", "m/a"}, false},
		{[]string{"-json", "-v", "m/a"}, false},
		{[]string{"-json", "-cover", "m/a"}, false},
		{[]string{"-json", "-failfast", "m/a"}, false},
		{[]string{"-json", "-p", "0", "m/a"}, false},
		{[]string{"-json", "m/a", "-run", "x"}, false},
		{[]string{"-json", "-run"}, false},
		{[]string{"-json"}, false},
	} {
		r.Args = c.words
		args, ok := vxengine.Args(r)
		if ok != (c.ok && runtime.GOOS != "windows") {
			t.Fatalf("%q: engine %v, want %v", c.words, ok, c.ok)
		}
		if ok && (!slices.Contains(args, "-all") || !slices.Contains(args, "--")) {
			t.Fatalf("%q: vxtest args %q run a selection", c.words, args)
		}
	}
	r.Args = []string{"-json", "m/a"}
	for name, rr := range map[string]vxengine.Request{
		"no cache":          {Dir: "/m", Args: r.Args, Environ: os.Environ(), Shared: true},
		"other environment": {Dir: "/m", Args: r.Args, Environ: os.Environ(), Cache: "/c"},
		"GOFLAGS":           {Dir: "/m", Args: r.Args, Environ: append(os.Environ(), "GOFLAGS=-mod=mod"), Shared: true, Cache: "/c"},
	} {
		if _, ok := vxengine.Args(rr); ok {
			t.Fatalf("%s: the engine must fall back to go test", name)
		}
	}
}

func TestAnUnsupportedWordRunsTheFallbackWithTheSameWords(t *testing.T) {
	dir := module(t, suite())
	words := slices.Concat([]string{"-json", "-count=1", "-failfast"}, pkgs)
	want := goTest(t, dir, words)
	got, fellBack := engine(t, dir, t.TempDir(), words)
	if !fellBack {
		t.Fatal("an unsupported word ran the engine")
	}
	same(t, want, got)
}

func TestASecondRunLinksNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the go shim is a shell script")
	}
	t.Setenv("GOFLAGS", "")
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	dir := module(t, suite())
	shim := t.TempDir()
	log := filepath.Join(shim, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\nexec '" + goBin + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shim, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	cache := t.TempDir()
	words := slices.Concat([]string{"-json", "-count=1"}, pkgs)
	if _, fellBack := engine(t, dir, cache, words); fellBack {
		t.Fatal("the first run fell back to go test")
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if _, fellBack := engine(t, dir, cache, words); fellBack {
		t.Fatal("the second run fell back to go test")
	}
	raw, err := os.ReadFile(log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) == 0 || f[0] != "env" {
			t.Fatalf("the second run started go %q; only go env may run when every binary is kept", strings.TrimSpace(line))
		}
	}
}
