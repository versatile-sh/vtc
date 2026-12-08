package gobin_test

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/gobin"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "go-keep" {
		os.Exit(gobin.Keep(os.Args[2], os.Args[3:], os.Environ()))
	}
	os.Exit(m.Run())
}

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

var suite = map[string]string{
	"a/a.go":         "package a\n\nfunc V() int { return 1 }\n",
	"a/a_test.go":    "package a\n\nimport \"testing\"\n\nfunc TestPass(t *testing.T) { t.Log(\"hi\") }\n\nfunc TestSkip(t *testing.T) { t.Skip(\"later\") }\n\nfunc TestSub(t *testing.T) { t.Run(\"x\", func(t *testing.T) {}) }\n",
	"b/b.go":         "package b\n",
	"b/b_test.go":    "package b\n\nimport \"testing\"\n\nfunc TestFail(t *testing.T) { t.Fatal(\"no\") }\n\nfunc TestOK(t *testing.T) {}\n",
	"c/c.go":         "package c\n",
	"w/w_test.go":    "package w\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestWhere(t *testing.T) { t.Log(\"ran \" + os.Args[0]) }\n",
	"x/v2/v_test.go": "package v2\n\nimport \"testing\"\n\nfunc TestV(t *testing.T) {}\n",
	"d/d_test.go":    "package d\n\nimport \"testing\"\n\nfunc TestPanic(t *testing.T) { panic(\"boom\") }\n",
	"f/f_test.go":    "package f\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestFirst(t *testing.T) {}\n\nfunc TestExit(t *testing.T) { os.Exit(1) }\n",
	"g/g_test.go":    "package g\n\nimport (\n\t\"log\"\n\t\"testing\"\n)\n\nfunc TestFirst(t *testing.T) {}\n\nfunc TestFatal(t *testing.T) { log.Fatal(\"boom\") }\n",
	"e/e_test.go":    "package e\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(3) }\n\nfunc TestE(t *testing.T) {}\n",
	"x/a/a.go":       "package a\n",
	"x/a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n",
}

var volatile = regexp.MustCompile(`0x[0-9a-f]+|goroutine [0-9]+|[0-9]{4}/[0-9]{2}/[0-9]{2} [0-9:]+`)

type outcome struct {
	code   int
	events []string
}

func events(t *testing.T, data []byte) []string {
	t.Helper()
	var out []string
	for line := range strings.Lines(string(data)) {
		var ev struct {
			Action, Package, Test, Output, OutputType string
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("not a JSON event: %q", line)
		}
		text := ev.Output
		if strings.HasPrefix(text, "ok  \t") || strings.HasPrefix(text, "FAIL\t") || strings.Contains(text, "--- ") {
			text = strings.Fields(text)[0]
		}
		if ev.Action == "output" && strings.HasPrefix(text, "=== ") {
			text = strings.Fields(text)[0]
		}
		text = volatile.ReplaceAllString(text, "#")
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s", ev.Package, ev.Test, ev.Action, text, ev.OutputType))
	}
	slices.Sort(out)
	return out
}

func goTest(t *testing.T, dir string, pkgs, flags []string) outcome {
	t.Helper()
	c := exec.Command("go", slices.Concat([]string{"test"}, flags, pkgs)...)
	c.Dir = dir
	out, err := c.Output()
	code := 0
	var e *exec.ExitError
	switch {
	case errors.As(err, &e):
		code = e.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	return outcome{code, events(t, out)}
}

func cached(t *testing.T, dir, cache string, pkgs, flags []string) outcome {
	t.Helper()
	var out, errs bytes.Buffer
	code := gobin.Run(context.Background(), gobin.Request{Dir: dir, Args: slices.Concat(flags, pkgs), Environ: os.Environ(), Now: time.Now, Stdout: &out, Stderr: &errs, Cache: cache})
	return outcome{code, events(t, out.Bytes())}
}

func same(t *testing.T, want, got outcome) {
	t.Helper()
	if want.code != got.code || !slices.Equal(want.events, got.events) {
		t.Fatalf("exit %d against go test's %d\ngot  %q\nwant %q", got.code, want.code, got.events, want.events)
	}
}

func TestRunGivesGoTestsEventsAndExitCode(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs := []string{"m/a", "m/b", "m/c", "m/d", "m/e", "m/x/a", "m/x/v2"}
	for _, flags := range [][]string{
		{"-json", "-count=1"},
		{"-json", "-count=1", "-p", "1"},
		{"-json", "-count=1", "-run", "^(TestPass|TestOK)$"},
		{"-json", "-count=1", "-skip", "^TestFail$", "-short"},
		{"-json", "-count=1", "-cover"},
		{"-json"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			want := goTest(t, dir, pkgs, flags)
			same(t, want, cached(t, dir, cache, pkgs, flags))
			same(t, want, cached(t, dir, cache, pkgs, flags))
		})
	}
}

func TestRunMatchesGoTestWhenATestEndsTheProcess(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	for _, pkgs := range [][]string{{"m/f"}, {"m/g"}, {"m/a", "m/f", "m/g"}} {
		flags := []string{"-json", "-count=1"}
		want := goTest(t, dir, pkgs, flags)
		if want.code == 0 {
			t.Fatalf("go test passed %v", pkgs)
		}
		same(t, want, cached(t, dir, cache, pkgs, flags))
	}
}

func TestRunBatchGivesEachJobGoTestsEventsFromOneBuild(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	flags := []string{"-json", "-count=1"}
	args := [][]string{
		slices.Concat(flags, []string{"m/a", "m/c"}),
		slices.Concat(flags, []string{"-run", "^TestFail$", "m/b"}),
		slices.Concat(flags, []string{"-run", "^TestOK$", "m/b"}),
		slices.Concat(flags, []string{"m/f"}),
	}
	outs := make([]bytes.Buffer, len(args))
	jobs := make([]gobin.Job, len(args))
	for i, a := range args {
		jobs[i] = gobin.Job{Args: a, Stdout: &outs[i], Stderr: io.Discard}
	}
	codes, _ := gobin.RunBatch(context.Background(), gobin.Request{Dir: dir, Environ: os.Environ(), Now: time.Now, Cache: cache}, jobs)
	for i, a := range args {
		i := i
		var pkgs []string
		var rest []string
		for _, w := range a {
			if strings.HasPrefix(w, "m/") {
				pkgs = append(pkgs, w)
			} else {
				rest = append(rest, w)
			}
		}
		same(t, goTest(t, dir, pkgs, rest), outcome{codes[i], events(t, outs[i].Bytes())})
	}
	if got := binaries(t, cache); len(got) != 3 {
		t.Fatalf("kept %d binaries, want one for each of a, b and f", len(got))
	}
}

func TestRunFallsBackToGoTestOnABuildOrVetFailure(t *testing.T) {
	files := map[string]string{
		"v/v.go":      "package v\n\nimport \"fmt\"\n\nfunc F() string { return fmt.Sprintf(\"%d\", \"x\") }\n",
		"v/v_test.go": "package v\n\nimport \"testing\"\n\nfunc TestV(t *testing.T) {}\n",
		"k/k.go":      "package k\n\nfunc F() int { return \"x\" }\n",
		"k/k_test.go": "package k\n\nimport \"testing\"\n\nfunc TestK(t *testing.T) {}\n",
	}
	dir := module(t, files)
	cache := t.TempDir()
	for _, pkgs := range [][]string{{"m/v"}, {"m/k"}} {
		flags := []string{"-json", "-count=1"}
		same(t, goTest(t, dir, pkgs, flags), cached(t, dir, cache, pkgs, flags))
	}
}

func TestRunRelinksOnlyAPackageWhoseBuildChanged(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs, flags := []string{"m/a", "m/x/a"}, []string{"-json", "-count=1"}
	cached(t, dir, cache, pkgs, flags)
	before := binaries(t, cache)
	if len(before) != 2 {
		t.Fatalf("kept %d binaries, want 2", len(before))
	}
	cached(t, dir, cache, pkgs, flags)
	if after := binaries(t, cache); !sameFiles(before, after) {
		t.Fatal("an unchanged package was linked again")
	}
	if err := os.WriteFile(filepath.Join(dir, "a/extra.go"), []byte("package a\n\nfunc W() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	same(t, goTest(t, dir, pkgs, flags), cached(t, dir, cache, pkgs, flags))
	after := binaries(t, cache)
	changed := 0
	for path, id := range after {
		if !os.SameFile(before[path], id) {
			changed++
		}
	}
	if changed != 1 {
		t.Fatalf("%d binaries relinked after one package changed, want 1", changed)
	}
}

func TestRunKeepsBinariesWhenFlagValuesAreSeparateWords(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs, flags := []string{"m/a"}, []string{"-json", "-count=1", "-run", "^(TestPass|TestSkip)$", "-timeout", "5m", "-p", "1"}
	same(t, goTest(t, dir, pkgs, flags), cached(t, dir, cache, pkgs, flags))
	if got := binaries(t, cache); len(got) != 1 {
		t.Fatalf("kept %d binaries, want 1: a shard command with -run <pattern> fell back to go test", len(got))
	}
}

func TestRunKeepsTheBinaryOfAMajorVersionPackage(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs, flags := []string{"m/x/v2"}, []string{"-json", "-count=1"}
	same(t, goTest(t, dir, pkgs, flags), cached(t, dir, cache, pkgs, flags))
	if got := binaries(t, cache); len(got) != 1 {
		t.Fatalf("kept %d binaries, want 1: go names the test binary of m/x/v2 x.test", len(got))
	}
}

func TestRunRunsTheKeptBinaryInsteadOfGoTest(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	for run := range 2 {
		got := cached(t, dir, cache, []string{"m/w"}, []string{"-json", "-count=1"})
		kept := slices.Collect(maps.Keys(binaries(t, cache)))
		if len(kept) != 1 || !slices.ContainsFunc(got.events, func(e string) bool { return strings.Contains(e, "ran "+kept[0]) }) {
			t.Fatalf("run %d: the test did not run from the kept binary %q: %q", run, kept, got.events)
		}
	}
}

func TestRunKeepsBinariesWithoutDebugInfoLikeGoTest(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads ELF sections")
	}
	dir := module(t, suite)
	cache := t.TempDir()
	cached(t, dir, cache, []string{"m/a"}, []string{"-json", "-count=1"})
	for bin := range binaries(t, cache) {
		f, err := elf.Open(bin)
		if err != nil {
			t.Fatal(err)
		}
		dwarf, symbols := f.Section(".debug_info"), f.Section(".symtab")
		_ = f.Close()
		if dwarf != nil || symbols != nil {
			t.Fatal("kept binary carries DWARF or a symbol table; go test links its test binaries with -s -w")
		}
	}
}

func binaries(t *testing.T, cache string) map[string]os.FileInfo {
	t.Helper()
	out := map[string]os.FileInfo{}
	suffix := testSuffix()
	paths, err := filepath.Glob(filepath.Join(cache, "*", "*"+suffix))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		out[p] = fi
	}
	return out
}

func sameFiles(a, b map[string]os.FileInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !os.SameFile(v, w) {
			return false
		}
	}
	return true
}

func TestAColdRunIsGoTestItselfAndTheRunsAfterItKeepEveryBinary(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs, flags := []string{"m/a", "m/b", "m/c", "m/f", "m/g", "m/x/v2"}, []string{"-json", "-count=1"}
	run := func() outcome {
		var out, errs bytes.Buffer
		code := gobin.Run(context.Background(), gobin.Request{Dir: dir, Args: slices.Concat(flags, pkgs), Environ: os.Environ(), Now: time.Now, Stdout: &out, Stderr: &errs, Cache: cache, Self: self})
		return outcome{code, events(t, out.Bytes())}
	}
	want := goTest(t, dir, pkgs, flags)
	same(t, want, run())
	kept := binaries(t, cache)
	if len(kept) != 5 {
		t.Fatalf("kept %d binaries after the cold run, want one for each package with tests", len(kept))
	}
	same(t, want, run())
	relinked := binaries(t, cache)
	same(t, want, run())
	if after := binaries(t, cache); !sameFiles(relinked, after) {
		t.Fatal("a third run linked a package again")
	}
}
