package prebuilt_test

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
	"time"

	"github.com/versatile-sh/vtc/internal/prebuilt"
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
	"x/v2/v_test.go": "package v2\n\nimport \"testing\"\n\nfunc TestV(t *testing.T) {}\n",
	"d/d_test.go":    "package d\n\nimport \"testing\"\n\nfunc TestPanic(t *testing.T) { panic(\"boom\") }\n",
	"e/e_test.go":    "package e\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(3) }\n\nfunc TestE(t *testing.T) {}\n",
	"x/a/a.go":       "package a\n",
	"x/a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n",
	"w/w.go":         "package w\n",
	"w/w_test.go":    "package w\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestWhere(t *testing.T) {\n\twd, _ := os.Getwd()\n\tt.Log(\"in \" + wd)\n}\n",
}

var suitePackages = []string{"m/a", "m/b", "m/c", "m/d", "m/e", "m/w", "m/x/a", "m/x/v2"}

var volatile = regexp.MustCompile(`0x[0-9a-f]+|goroutine [0-9]+`)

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
		if strings.HasPrefix(text, "ok  \t") || strings.HasPrefix(text, "FAIL\t") || strings.Contains(text, "--- ") {
			text = strings.Fields(text)[0]
		}
		if ev.Action == "output" && strings.HasPrefix(text, "=== ") {
			text = strings.Fields(text)[0]
		}
		text = volatile.ReplaceAllString(text, "#")
		out = append(out, fmt.Sprintf("%s|%s|%s|%s", ev.Package, ev.Test, ev.Action, text))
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

func build(t *testing.T, dir, flags string, pkgs []string) (string, prebuilt.Built) {
	t.Helper()
	out := filepath.Join(dir, ".shinsoku", "build")
	b, err := prebuilt.Build(context.Background(), prebuilt.BuildRequest{Dir: dir, Environ: os.Environ(), Flags: flags, Packages: pkgs, Plan: "sha256:p", Out: out})
	if err != nil {
		t.Fatal(err)
	}
	return out, b
}

func run(t *testing.T, dir, out string, environ []string, pkgs, flags []string) outcome {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := prebuilt.Run(context.Background(), prebuilt.RunRequest{Dir: dir, Build: out, Args: slices.Concat(flags, pkgs), Environ: environ, Now: time.Now, Stdout: &stdout, Stderr: &stderr})
	return outcome{code, events(t, stdout.Bytes())}
}

func same(t *testing.T, want, got outcome) {
	t.Helper()
	if want.code != got.code || !slices.Equal(want.events, got.events) {
		t.Fatalf("exit %d against go test's %d\ngot  %q\nwant %q", got.code, want.code, got.events, want.events)
	}
}

func TestRunGivesGoTestsEventsAndExitCode(t *testing.T) {
	dir := module(t, suite)
	out, b := build(t, dir, "-count=1", suitePackages)
	if b.Binaries != 7 || b.NoTests != 1 || b.Left != 0 {
		t.Fatalf("built %+v, want 7 binaries, 1 package without test files, none left", b)
	}
	for _, flags := range [][]string{
		{"-json", "-count=1"},
		{"-json", "-count=1", "-p", "1"},
		{"-json", "-count=1", "-run", "^(TestPass|TestOK)$"},
		{"-json", "-count=1", "-skip", "^TestFail$", "-short"},
		{"-json", "-count=1", "-timeout=0"},
		{"-json", "-count=1", "-cover"},
		{"-json"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			same(t, goTest(t, dir, suitePackages, flags), run(t, dir, out, os.Environ(), suitePackages, flags))
		})
	}
}

func TestRunRunsEachBinaryInItsPackageDirectoryAsGoTestDoes(t *testing.T) {
	dir := module(t, suite)
	out, _ := build(t, dir, "-count=1", []string{"m/w"})
	got := run(t, dir, out, os.Environ(), []string{"m/w"}, []string{"-json", "-count=1"})
	if !slices.ContainsFunc(got.events, func(e string) bool { return strings.HasSuffix(e, "in "+filepath.Join(dir, "w")+"\n") }) {
		t.Fatalf("the test did not run in its package directory: %q", got.events)
	}
}

func TestBuildLeavesAFailingBuildOrVetToGoTest(t *testing.T) {
	files := map[string]string{
		"v/v.go":      "package v\n\nimport \"fmt\"\n\nfunc F() string { return fmt.Sprintf(\"%d\", \"x\") }\n",
		"v/v_test.go": "package v\n\nimport \"testing\"\n\nfunc TestV(t *testing.T) {}\n",
		"k/k.go":      "package k\n\nfunc F() int { return \"x\" }\n",
		"k/k_test.go": "package k\n\nimport \"testing\"\n\nfunc TestK(t *testing.T) {}\n",
		"n/n.go":      "package n\n\nimport \"fmt\"\n\nfunc F() string { return fmt.Sprintf(\"%d\", \"x\") }\n",
	}
	dir := module(t, files)
	for _, pkg := range []string{"m/v", "m/k", "m/n"} {
		t.Run(pkg, func(t *testing.T) {
			out, b := build(t, dir, "-count=1", []string{pkg})
			if b.Binaries != 0 || b.NoTests != 0 || b.Left != 1 {
				t.Fatalf("built %+v, want the package left to go test", b)
			}
			flags := []string{"-json", "-count=1"}
			same(t, goTest(t, dir, []string{pkg}, flags), run(t, dir, out, os.Environ(), []string{pkg}, flags))
		})
	}
}

func TestBuildRefusesFlagsGoTestMustRunItself(t *testing.T) {
	dir := module(t, suite)
	for _, flags := range []string{"", "-count=2", "-cover -count=1", "-count=1 -coverprofile=c.out"} {
		_, err := prebuilt.Build(context.Background(), prebuilt.BuildRequest{Dir: dir, Environ: os.Environ(), Flags: flags, Packages: []string{"m/a"}, Plan: "sha256:p", Out: filepath.Join(dir, ".shinsoku", "build")})
		if !errors.Is(err, prebuilt.ErrFlags) {
			t.Fatalf("flags %q: %v, want ErrFlags", flags, err)
		}
	}
}

func TestBuildWritesAManifestBoundToThePlan(t *testing.T) {
	dir := module(t, suite)
	out, _ := build(t, dir, "-count=1 -timeout=0", []string{"m/a", "m/c", "m/x/a"})
	m, err := prebuilt.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if m.Plan != "sha256:p" || m.Flags != "-count=1 -timeout=0" || len(m.Packages) != 3 || !m.Packages["m/c"].NoTests {
		t.Fatalf("manifest %+v", m)
	}
	if a, xa := m.Packages["m/a"], m.Packages["m/x/a"]; a.Binary == "" || xa.Binary == "" || a.Binary == xa.Binary || a.SHA256 == "" {
		t.Fatalf("two packages named a need two binaries: %+v %+v", a, xa)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(filepath.Join(out, filepath.FromSlash(m.Packages["m/a"].Binary))); err != nil || fi.Mode()&0o111 == 0 {
			t.Fatalf("binary of m/a: %v", err)
		}
	}
}

func TestBuildKeepsTheTest2JSONToolForTheShards(t *testing.T) {
	dir := module(t, suite)
	out, _ := build(t, dir, "-count=1", suitePackages)
	m, err := prebuilt.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if m.Test2JSON == "" || m.Test2JSONSum == "" {
		t.Fatalf("manifest %+v keeps no test2json", m)
	}
	if _, err := os.Stat(filepath.Join(out, m.Test2JSON)); err != nil {
		t.Fatal(err)
	}
	flags := []string{"-json", "-count=1"}
	same(t, goTest(t, dir, suitePackages, flags), run(t, dir, out, os.Environ(), suitePackages, flags))
}

func TestRunUsesGoTest2JSONWhenTheKeptToolChanged(t *testing.T) {
	dir := module(t, suite)
	out, _ := build(t, dir, "-count=1", suitePackages)
	m, err := prebuilt.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, m.Test2JSON), []byte("not a program"), 0o700); err != nil {
		t.Fatal(err)
	}
	flags := []string{"-json", "-count=1"}
	same(t, goTest(t, dir, suitePackages, flags), run(t, dir, out, os.Environ(), suitePackages, flags))
}

var durations = regexp.MustCompile(`[0-9]+\.[0-9]+s`)

func exact(t *testing.T, data []byte) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for line := range strings.Lines(string(data)) {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("not a JSON event: %q", line)
		}
		if _, ok := ev["Time"]; !ok {
			t.Fatalf("event without Time: %q", line)
		}
		delete(ev, "Time")
		if _, ok := ev["Elapsed"]; ok {
			ev["Elapsed"] = "#"
		}
		if o, ok := ev["Output"].(string); ok {
			ev["Output"] = volatile.ReplaceAllString(durations.ReplaceAllString(o, "#s"), "#")
		}
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		pkg, _ := ev["Package"].(string)
		out[pkg] = append(out[pkg], string(b))
	}
	return out
}

func TestRunWritesEachPackagesEventsInGoTestsOrder(t *testing.T) {
	dir := module(t, suite)
	out, _ := build(t, dir, "-count=1", suitePackages)
	for _, flags := range [][]string{
		{"-json", "-count=1"},
		{"-json", "-count=1", "-run", "^TestNone$"},
		{"-json", "-count=1", "-short", "-timeout=0"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			c := exec.Command("go", slices.Concat([]string{"test"}, flags, suitePackages)...)
			c.Dir = dir
			ref, _ := c.Output()
			var stdout, stderr bytes.Buffer
			prebuilt.Run(context.Background(), prebuilt.RunRequest{Dir: dir, Build: out, Args: slices.Concat(flags, suitePackages), Environ: os.Environ(), Now: time.Now, Stdout: &stdout, Stderr: &stderr})
			want, got := exact(t, ref), exact(t, stdout.Bytes())
			for pkg := range mergedKeys(want, got) {
				if !slices.Equal(want[pkg], got[pkg]) {
					t.Errorf("events of %q differ from go test's\ngot:\n%s\nwant:\n%s", pkg, strings.Join(got[pkg], "\n"), strings.Join(want[pkg], "\n"))
				}
			}
		})
	}
}

func mergedKeys(a, b map[string][]string) map[string]bool {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	return keys
}

func TestRunLeavesTestFlagsInGOFLAGSToGoTest(t *testing.T) {
	dir := module(t, suite)
	out, _ := build(t, dir, "-count=1", []string{"m/a"})
	environ := append(os.Environ(), "GOFLAGS=-short")
	flags := []string{"-json", "-count=1"}
	c := exec.Command("go", slices.Concat([]string{"test"}, flags, []string{"m/a"})...)
	c.Dir, c.Env = dir, environ
	ref, _ := c.Output()
	got := run(t, dir, out, environ, []string{"m/a"}, flags)
	if want := events(t, ref); !slices.Equal(want, got.events) {
		t.Fatalf("got %q\nwant %q", got.events, want)
	}
}

func TestRunLeavesAShardWithOtherBuildSettingsToGoTest(t *testing.T) {
	dir := module(t, map[string]string{
		"g/g.go":            "package g\n",
		"g/g_test.go":       "package g\n\nimport \"testing\"\n\nfunc TestAlways(t *testing.T) {}\n",
		"g/g_extra_test.go": "//go:build extra\n\npackage g\n\nimport \"testing\"\n\nfunc TestTagged(t *testing.T) { t.Fatal(\"the tagged test ran\") }\n",
	})
	out, _ := build(t, dir, "-count=1", []string{"m/g"})
	m, err := prebuilt.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if m.Env["GOFLAGS"] != "" || m.Env["GOVERSION"] != m.Version {
		t.Fatalf("manifest env %v must hold the build's go env values", m.Env)
	}
	flags := []string{"-json", "-count=1"}
	for _, setting := range []string{"GOFLAGS=-tags=extra", "GOFLAGS=-tags=extra -gcflags=-N"} {
		t.Run(setting, func(t *testing.T) {
			environ := append(os.Environ(), setting)
			c := exec.Command("go", slices.Concat([]string{"test"}, flags, []string{"m/g"})...)
			c.Dir, c.Env = dir, environ
			ref, err := c.Output()
			code := 0
			var e *exec.ExitError
			if errors.As(err, &e) {
				code = e.ExitCode()
			}
			got := run(t, dir, out, environ, []string{"m/g"}, flags)
			same(t, outcome{code, events(t, ref)}, got)
		})
	}
}

func TestAShardOfAPackageThatFailsOnlyVetGivesGoTestsResult(t *testing.T) {
	dir := module(t, map[string]string{
		"v/v.go":      "package v\n",
		"v/v_test.go": "package v\n\nimport (\n\t\"fmt\"\n\t\"testing\"\n)\n\nfunc TestV(t *testing.T) { fmt.Printf(\"%d\\n\", \"x\") }\n",
		"a/a.go":      "package a\n",
		"a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",
	})
	out, b := build(t, dir, "-count=1", []string{"m/a", "m/v"})
	m, err := prebuilt.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := m.Packages["m/v"]; ok && e.Binary != "" {
		t.Fatalf("a package that fails vet got a binary %+v (%+v); go test would not run it", e, b)
	}
	flags := []string{"-json", "-count=1"}
	want := goTest(t, dir, []string{"m/a", "m/v"}, flags)
	if want.code == 0 {
		t.Fatalf("go test must fail on the vet finding: %q", want.events)
	}
	same(t, want, run(t, dir, out, os.Environ(), []string{"m/a", "m/v"}, flags))
}
