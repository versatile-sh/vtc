package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/depwarm"
)

const depsModulePath = "example.com/depwarm"

var depsCompiledLine = regexp.MustCompile(`: (\d+) compiled, (\d+) cached`)

func depsModule(t *testing.T, project string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{
		"go.mod":                           "module " + depsModulePath + "\n\ngo 1.21\n\nrequire example.com/lib v1.0.0\n",
		"vendor/modules.txt":               "# example.com/lib v1.0.0\n## explicit; go 1.21\nexample.com/lib\n",
		"vendor/example.com/lib/lib.go":    "package lib\n\nimport \"strings\"\n\nfunc Upper(s string) string { return strings.ToUpper(s) + suffix }\n",
		"vendor/example.com/lib/plain.go":  "//go:build !fixture\n\npackage lib\n\nconst suffix = \"\"\n",
		"vendor/example.com/lib/tagged.go": "//go:build fixture\n\npackage lib\n\nconst suffix = \"!\"\n",
		"a/a.go":                           "package a\n\nimport \"example.com/lib\"\n\nfunc Shout(s string) string { return lib.Upper(s) }\n",
		"a/a_test.go":                      "package a\n\nimport \"testing\"\n\nfunc TestShout(t *testing.T) {\n\tif Shout(\"a\") == \"\" {\n\t\tt.Fatal(\"empty\")\n\t}\n}\n",
		"shinsoku.yml":                     project,
	})
	commitAll(t, dir, ".shinsoku/\n")
	return dir
}

func depsEnv(t *testing.T, dir string) app.Env {
	t.Helper()
	needGo(t)
	if runtime.GOOS == "windows" {
		t.Skip("the fixture runs go test through a shell step written for Unix")
	}
	return newEnv(t, dir, "GOCACHE="+t.TempDir(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "GODEBUG=")
}

func warmed(t *testing.T, env app.Env, args ...string) int {
	t.Helper()
	r := mustCLI(t, env, app.ExitOK, append([]string{"deps", "warm"}, args...)...)
	m := depsCompiledLine.FindStringSubmatch(r.stdout)
	if m == nil {
		t.Fatalf("deps warm printed no compiled count:\n%s", r.stdout)
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func depCounts(t *testing.T, graph string) depwarm.Counts {
	t.Helper()
	data, err := os.ReadFile(graph)
	if err != nil {
		t.Fatal(err)
	}
	local := func(p string) bool { return p == depsModulePath || strings.HasPrefix(p, depsModulePath+"/") }
	c, err := depwarm.Count(data, func(p string) bool { return depwarm.Dependency(p, local) })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func goTestGraph(t *testing.T, env app.Env, flags ...string) depwarm.Counts {
	t.Helper()
	graph := filepath.Join(t.TempDir(), "graph.json")
	args := append(append([]string{"test", "-count=1", "-debug-actiongraph=" + graph}, flags...), "./...")
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir, cmd.Env = env.Dir, env.Environ
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return depCounts(t, graph)
}

func assertNothingRecompiled(t *testing.T, label string, c depwarm.Counts) {
	t.Helper()
	if c.Built == 0 {
		t.Fatalf("%s: the action graph holds no dependency build at all, so it proves nothing", label)
	}
	if len(c.Compiled) > 0 || len(c.Vetted) > 0 {
		t.Fatalf("%s: after deps warm the test run compiled %d of %d dependencies %q and vetted %q again",
			label, len(c.Compiled), c.Built, c.Compiled, c.Vetted)
	}
}

func TestDepsWarmLeavesARunNoDependencyToCompile(t *testing.T) {
	graph := filepath.Join(t.TempDir(), "graph.json")
	project := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: " +
		strconv.Quote("go test -count=1 -tags=fixture -debug-actiongraph="+graph+" ./...") + "\n"
	dir := depsModule(t, project)
	env := depsEnv(t, dir)
	if n := warmed(t, env, "--tags", "fixture"); n == 0 {
		t.Fatal("deps warm on an empty build cache compiled nothing")
	}
	if n := warmed(t, env, "--tags", "fixture"); n != 0 {
		t.Fatalf("a second deps warm compiled %d packages; it must be idempotent", n)
	}
	runJSONCLI(t, env, "run", "--json")
	assertNothingRecompiled(t, "shinsoku run", depCounts(t, graph))
	if !raceSupported() {
		return
	}
	c := goTestGraph(t, env, "-race", "-tags=fixture")
	if !slices.Contains(c.Compiled, "example.com/lib") {
		t.Fatalf("a -race run after a plain warm compiled %q: the counter misses a flavor change", c.Compiled)
	}
}

func TestDepsWarmRaceCoverLeavesGoTestNoDependencyToCompile(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" || runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("-race needs linux or darwin on amd64 or arm64")
	}
	dir := depsModule(t, "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n")
	env := depsEnv(t, dir)
	if n := warmed(t, env, "--flags=-race -cover"); n == 0 {
		t.Fatal("deps warm --flags=-race -cover on an empty build cache compiled nothing")
	}
	assertNothingRecompiled(t, "go test -race -cover", goTestGraph(t, env, "-race", "-cover"))
}

func raceSupported() bool {
	return (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
}
