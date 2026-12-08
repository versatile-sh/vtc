package app_test

import (
	"bytes"
	"context"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func twoPackageModule(extra map[string]string) map[string]string {
	files := map[string]string{
		"go.mod":       "module example.com/two\n\ngo 1.21\n",
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: build\n        run: go build ./...\n      - id: test\n        run: go test -count=1 ./...\n        needs: [build]\n        split: {by: gotest, target: 200ms, flags: \"-count=1\"}\n",
		".gitignore":   ".shinsoku/\nout/\n",
		"a/a.go":       "package a\n\nfunc A() int { return 1 }\n",
		"a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",
		"b/b.go":       "package b\n\nimport \"example.com/two/a\"\n\nfunc B() int { return a.A() + 1 }\n",
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"c/c.go":       "package c\n\nfunc C() int { return 3 }\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	return files
}

func goEnv(t *testing.T, dir string) app.Env {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Fatalf("%s differs (rerun with -update to rewrite it):\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

func TestGraphPrintsTheTaskAndPackageGraph(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, twoPackageModule(nil))
	env := goEnv(t, dir)

	tasks := cli(t, env, "graph")
	if tasks.code != app.ExitOK {
		t.Fatalf("graph: %d\n%s%s", tasks.code, tasks.stdout, tasks.stderr)
	}
	golden(t, "graph-tasks.dot.golden", tasks.stdout)

	packages := cli(t, env, "graph", "--packages", "--format", "mermaid")
	if packages.code != app.ExitOK {
		t.Fatalf("graph --packages: %d\n%s%s", packages.code, packages.stdout, packages.stderr)
	}
	golden(t, "graph-packages.mmd.golden", packages.stdout)

	bad := cli(t, env, "graph", "--format", "svg")
	if bad.code != app.ExitUsage || !strings.Contains(bad.stderr, "svg") {
		t.Fatalf("unknown format: %d\n%s", bad.code, bad.stderr)
	}
}

func TestRunGraphPrintsOrWritesTheGraphInsteadOfRunning(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, twoPackageModule(nil))
	env := goEnv(t, dir)

	onlyBuild := cli(t, env, "run", "--graph", "build")
	if onlyBuild.code != app.ExitOK || !strings.Contains(onlyBuild.stdout, `"build"`) || strings.Contains(onlyBuild.stdout, `"test"`) {
		t.Fatalf("run --graph build: %d\n%s%s", onlyBuild.code, onlyBuild.stdout, onlyBuild.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, ".shinsoku", "runs")); err == nil {
		t.Fatal("--graph ran the tasks")
	}

	written := cli(t, env, "run", "--graph=tasks.json")
	if written.code != app.ExitOK || !strings.Contains(written.stdout, "written to tasks.json") {
		t.Fatalf("run --graph=tasks.json: %d\n%s%s", written.code, written.stdout, written.stderr)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tasks.json"))
	if err != nil || !strings.Contains(string(data), `"id": "test"`) {
		t.Fatalf("graph file: %v\n%s", err, data)
	}

	html := cli(t, env, "run", "--graph=tasks.html")
	if html.code != app.ExitUsage || !strings.Contains(html.stderr, "html is not supported") {
		t.Fatalf("html: %d\n%s", html.code, html.stderr)
	}
	both := cli(t, env, "run", "--graph", "--dry")
	if both.code != app.ExitUsage {
		t.Fatalf("--graph with --dry: %d", both.code)
	}
}

func TestPruneWritesOnlyWhatThePackagesNeed(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, twoPackageModule(map[string]string{"b/testdata/x.txt": "x\n", "c/skip.txt": "no\n"}))
	env := goEnv(t, dir)

	res := cli(t, env, "prune", "./b")
	if res.code != app.ExitOK {
		t.Fatalf("prune: %d\n%s%s", res.code, res.stdout, res.stderr)
	}
	want := []string{"a/a.go", "b/b.go", "b/b_test.go", "b/testdata/x.txt", "go.mod", "shinsoku.yml"}
	if got := tree(t, filepath.Join(dir, "out")); !slices.Equal(got, want) {
		t.Fatalf("pruned tree:\n got %v\nwant %v\n%s", got, want, res.stdout)
	}

	again := cli(t, env, "prune", "./b")
	if again.code != app.ExitUsage || !strings.Contains(again.stderr, "not empty") {
		t.Fatalf("prune into a used out dir: %d\n%s", again.code, again.stderr)
	}

	docker := cli(t, env, "prune", "./a", "--docker", "--out-dir", "dk")
	if docker.code != app.ExitOK {
		t.Fatalf("prune --docker: %d\n%s%s", docker.code, docker.stdout, docker.stderr)
	}
	if got, want := tree(t, filepath.Join(dir, "dk")), []string{"deps/go.mod", "full/a/a.go", "full/a/a_test.go", "full/go.mod", "full/shinsoku.yml"}; !slices.Equal(got, want) {
		t.Fatalf("docker tree:\n got %v\nwant %v", got, want)
	}

	none := cli(t, env, "prune")
	if none.code != app.ExitUsage {
		t.Fatalf("prune with no package: %d", none.code)
	}
}

func tree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestWatchRerunsATaskAChangeReachesAndStopsCleanly(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(t.TempDir(), "runs.txt")
	writeFiles(t, dir, map[string]string{
		"go.mod":       "module example.com/w\n\ngo 1.21\n",
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: build\n        run: echo x >> " + counter + "\n        inputs: [\"**/*.go\"]\n",
		".gitignore":   ".shinsoku/\n",
		"a/a.go":       "package a\n",
	})
	env := goEnv(t, dir)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out lockedBuffer
	done := make(chan int, 1)
	go func() {
		done <- app.Run(ctx, env, []string{"watch", "--interval", "20ms", "--debounce", "20ms", "build"}, &out, &out)
	}()
	runs := func() int {
		data, _ := os.ReadFile(counter)
		return strings.Count(string(data), "x")
	}
	waitFor(t, "the first run", func() bool { return runs() == 1 })
	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nconst X = 1\n"})
	waitFor(t, "the rerun", func() bool { return runs() == 2 })
	writeFiles(t, dir, map[string]string{"notes.txt": "not a Go file\n"})
	time.Sleep(300 * time.Millisecond)
	if n := runs(); n != 2 {
		t.Fatalf("a file no input matches reran the task: %d runs\n%s", n, out.String())
	}
	cancel()
	select {
	case code := <-done:
		if code != app.ExitOK {
			t.Fatalf("exit %d after cancel\n%s", code, out.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("watch did not stop\n%s", out.String())
	}
	if !strings.Contains(out.String(), "a/a.go changed") {
		t.Fatalf("the rerun does not say what caused it:\n%s", out.String())
	}
}

func TestWatchRefusesAnUnknownTask(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, twoPackageModule(nil))
	res := cli(t, goEnv(t, dir), "watch", "nope")
	if res.code != app.ExitUsage || !strings.Contains(res.stderr, `no task "nope"`) {
		t.Fatalf("%d\n%s", res.code, res.stderr)
	}
}

func TestEveryNewCommandAnswersHelp(t *testing.T) {
	env := newEnv(t, t.TempDir())
	for _, c := range []string{"graph", "watch", "prune"} {
		res := cli(t, env, c, "--help")
		if res.code != app.ExitOK || !strings.Contains(res.stdout, "usage: shinsoku "+c) {
			t.Fatalf("%s --help: %d\n%s%s", c, res.code, res.stdout, res.stderr)
		}
	}
	if res := cli(t, env, "run", "--help"); !strings.Contains(res.stdout, "--graph") {
		t.Fatalf("run --help does not list --graph:\n%s", res.stdout)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
