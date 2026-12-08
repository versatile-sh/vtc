package gobin_test

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/versatile-sh/shinsoku/gobin"
	"github.com/versatile-sh/shinsoku/tmpslot"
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
	code := gobin.Run(context.Background(), gobin.Request{Dir: dir, Args: slices.Concat(flags, pkgs), Environ: os.Environ(), Stdout: &out, Stderr: &errs, Cache: cache})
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

func TestRunRunsTheKeptBinaryOnceItIsLinked(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	cached(t, dir, cache, []string{"m/w"}, []string{"-json", "-count=1"})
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
	err := filepath.WalkDir(cache, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, testSuffix()) {
			return err
		}
		fi, err := os.Stat(p)
		out[p] = fi
		return err
	})
	if err != nil {
		t.Fatal(err)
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

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunNeverServesAPassAfterTheSourceBreaksTheTest(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs, flags := []string{"m/a"}, []string{"-json", "-count=1"}
	if got := cached(t, dir, cache, pkgs, flags); got.code != 0 {
		t.Fatalf("first run failed: %q", got.events)
	}
	write(t, dir, "a/a.go", "package a\n\nfunc V() int { return 1 }\n\nfunc init() { panic(\"broken\") }\n")
	want := goTest(t, dir, pkgs, flags)
	if want.code == 0 {
		t.Fatal("go test passed a package that panics in init")
	}
	same(t, want, cached(t, dir, cache, pkgs, flags))
}

func TestRunLinksAgainWhenTheBuildEnvironmentChanges(t *testing.T) {
	dir := module(t, map[string]string{
		"e/on.go":     "//go:build cgo\n\npackage e\n\nconst Mode = \"1\"\n",
		"e/off.go":    "//go:build !cgo\n\npackage e\n\nconst Mode = \"0\"\n",
		"e/e_test.go": "package e\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMode(t *testing.T) {\n\tif got := os.Getenv(\"CGO_ENABLED\"); got != Mode {\n\t\tt.Fatalf(\"built with CGO_ENABLED=%s, run with %s\", Mode, got)\n\t}\n}\n",
	})
	cache := t.TempDir()
	pkgs, flags := []string{"m/e"}, []string{"-json", "-count=1"}
	for _, cgo := range []string{"1", "0", "1"} {
		var out bytes.Buffer
		environ := append(os.Environ(), "CGO_ENABLED="+cgo)
		if code := gobin.Run(context.Background(), gobin.Request{Dir: dir, Args: slices.Concat(flags, pkgs), Environ: environ, Stdout: &out, Stderr: io.Discard, Cache: cache}); code != 0 {
			t.Fatalf("CGO_ENABLED=%s: exit %d, a binary built for the other value ran: %s", cgo, code, out.String())
		}
	}
}

func TestRunKeepsBothBinariesWhenTwoPackagesShareAName(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs, flags := []string{"m/a", "m/x/a", "m/b"}, []string{"-json", "-count=1"}
	want := goTest(t, dir, pkgs, flags)
	same(t, want, cached(t, dir, cache, pkgs, flags))
	before := binaries(t, cache)
	if len(before) != 3 {
		t.Fatalf("kept %d binaries, want 3", len(before))
	}
	same(t, want, cached(t, dir, cache, pkgs, flags))
	if !sameFiles(before, binaries(t, cache)) {
		t.Fatal("an unchanged package was linked again")
	}
}

func TestRunDropsTheBinariesOfARunThatDidNotFinish(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs, flags := []string{"m/a"}, []string{"-json", "-count=1"}
	cached(t, dir, cache, pkgs, flags)
	kept := binaries(t, cache)
	if len(kept) != 1 {
		t.Fatalf("kept %d binaries, want 1", len(kept))
	}
	for bin := range kept {
		data, err := os.ReadFile(bin)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, data[:len(data)/2], 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Dir(filepath.Dir(bin)), "running", "")
	}
	same(t, goTest(t, dir, pkgs, flags), cached(t, dir, cache, pkgs, flags))
}

func TestRunGivesConcurrentRunsTheirOwnBinaries(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	pkgs, flags := []string{"m/a", "m/b", "m/x/a"}, []string{"-json", "-count=1"}
	want := goTest(t, dir, pkgs, flags)
	got := make([]outcome, 4)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() {
			var out bytes.Buffer
			code := gobin.Run(context.Background(), gobin.Request{Dir: dir, Args: slices.Concat(flags, pkgs), Environ: os.Environ(), Stdout: &out, Stderr: io.Discard, Cache: cache})
			got[i] = outcome{code, events(t, out.Bytes())}
		})
	}
	wg.Wait()
	for _, g := range got {
		same(t, want, g)
	}
}

func TestRunPassesWordsItCannotKeepBinariesForToGoTest(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	for _, a := range [][]string{
		{"-json", "-count=1", "./a"},
		{"-json", "-count=1", "-ldflags=-X=m/a.v=1", "m/a"},
		{"-json", "-count=2", "m/a"},
		{"-json", "-count=1", "-cover", "m/a"},
	} {
		var out bytes.Buffer
		code := gobin.Run(context.Background(), gobin.Request{Dir: dir, Args: a, Environ: os.Environ(), Stdout: &out, Stderr: io.Discard, Cache: cache})
		n := len(a) - 1
		same(t, goTest(t, dir, a[n:], a[:n]), outcome{code, events(t, out.Bytes())})
		if got := binaries(t, cache); len(got) != 0 {
			t.Fatalf("%v kept %d binaries, want plain go test", a, len(got))
		}
	}
}

func TestRunTakesAnUnchangedBinaryFromAnotherFolderWhenItsOwnIsHeld(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("binaries are taken from another folder only where a link never writes through to a running binary")
	}
	dir := module(t, suite)
	cache := t.TempDir()
	flags := []string{"-json", "-count=1"}
	cached(t, dir, cache, []string{"m/a", "m/b"}, flags)
	locks, err := filepath.Glob(filepath.Join(cache, "*", "0.lock"))
	if err != nil || len(locks) != 1 {
		t.Fatalf("want one kept folder, got %v (%v)", locks, err)
	}
	var first os.FileInfo
	for bin, fi := range binaries(t, cache) {
		if filepath.Base(bin) == "b"+testSuffix() {
			first = fi
		}
	}
	base := filepath.Dir(locks[0])
	for _, name := range []string{"", ".lock"} {
		if err := os.Rename(filepath.Join(base, "0"+name), filepath.Join(base, "2"+name)); err != nil {
			t.Fatal(err)
		}
	}
	held, err := tmpslot.Keep(base)
	if err != nil {
		t.Fatal(err)
	}
	pkgs := []string{"m/b"}
	same(t, goTest(t, dir, pkgs, flags), cached(t, dir, cache, pkgs, flags))
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	shared := 0
	for bin, fi := range binaries(t, cache) {
		if filepath.Base(bin) == "b"+testSuffix() && os.SameFile(first, fi) {
			shared++
		}
	}
	if first == nil || shared != 2 {
		t.Fatal("a run in the second folder linked b again instead of taking the unchanged binary of the first")
	}
}

func TestRunNeverTakesABinaryFromAFolderWhoseRunDidNotFinish(t *testing.T) {
	dir := module(t, suite)
	cache := t.TempDir()
	flags := []string{"-json", "-count=1"}
	cached(t, dir, cache, []string{"m/a"}, flags)
	locks, err := filepath.Glob(filepath.Join(cache, "*", "0.lock"))
	if err != nil || len(locks) != 1 {
		t.Fatalf("want one kept folder, got %v (%v)", locks, err)
	}
	base := filepath.Dir(locks[0])
	cut := filepath.Join(base, "2", "0")
	if err := os.MkdirAll(cut, 0o700); err != nil {
		t.Fatal(err)
	}
	whole, err := os.ReadFile(filepath.Join(base, "0", "0", "a"+testSuffix()))
	if err != nil {
		t.Fatal(err)
	}
	write(t, cut, "a"+testSuffix(), string(whole[:len(whole)/2]))
	write(t, filepath.Join(base, "2"), "running", "")
	write(t, base, "2.lock", "")
	held, err := tmpslot.Keep(base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	pkgs := []string{"m/a"}
	same(t, goTest(t, dir, pkgs, flags), cached(t, dir, cache, pkgs, flags))
}
