//go:build unix

package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func spawnLog(t *testing.T) string {
	t.Helper()
	needGo(t)
	return spawnLogOf(t, "go")
}

func spawnLogOf(t *testing.T, tool string) string {
	t.Helper()
	real, err := exec.LookPath(tool)
	if err != nil {
		t.Fatal(err)
	}
	dir, log := t.TempDir(), filepath.Join(t.TempDir(), tool+"-spawns.log")
	if tool == "go" {
		dir = toolchainShaped(t, real, log, dir)
	} else {
		script := "#!/bin/sh\necho \"$@\" >> '" + log + "'\nexec '" + real + "' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(dir, tool), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

const loggingGoSource = `package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func main() {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		os.Exit(2)
	}
	conf, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(exe)), "wrapper.conf"))
	if err != nil {
		os.Exit(2)
	}
	real, log, ok := strings.Cut(strings.TrimSpace(string(conf)), "\n")
	if !ok {
		os.Exit(2)
	}
	f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		os.Exit(2)
	}
	_, err = f.WriteString(strings.Join(os.Args[1:], " ") + "\n")
	if cerr := f.Close(); err != nil || cerr != nil {
		os.Exit(2)
	}
	_ = syscall.Exec(real, append([]string{real}, os.Args[1:]...), os.Environ())
	os.Exit(127)
}
`

func toolchainShaped(t *testing.T, real, log, root string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	version, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(resolved)), "VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), version, 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	for _, d := range []string{bin, filepath.Join(root, "src", "runtime"), filepath.Join(root, "pkg", "tool")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "wrapper.conf"), []byte(real+"\n"+log+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(src, []byte(loggingGoSource), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), real, "build", "-o", filepath.Join(bin, "go"), src)
	cmd.Dir = filepath.Dir(src)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the logging go: %v\n%s", err, b)
	}
	t.Setenv("GOROOT", "")
	return bin
}

func TestAnUnchangedSplitRunStartsGoWithNothingButItsShardCommandsAndThreeQuestions(t *testing.T) {
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, local: shards, shards: 2, tests: true, overhead: 1ms}\n"
	dir := goCacheRepo(t, yml)
	seedTimes(t, dir)
	log := spawnLog(t)
	env := goCacheEnv(t, dir)
	runJSONCLI(t, env, "run", "--json")
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	runJSONCLI(t, env, "run", "--json")
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var questions, tests []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(line, "test ") {
			tests = append(tests, line)
		} else {
			questions = append(questions, line)
		}
	}
	for _, line := range tests {
		if !strings.HasPrefix(line, "test -json ") {
			t.Fatalf("go test started outside a shard command: %q", tests)
		}
	}
	if len(questions) > 3 {
		t.Fatalf("an unchanged run asked go %d questions, want at most 3 (list, list of test files; go env is answered from its cache): %q", len(questions), questions)
	}
	for _, q := range questions {
		if strings.HasPrefix(q, "version") || strings.HasPrefix(q, "env") {
			t.Fatalf("go %s started on its own: the cached go env -json already answers GOFLAGS and GOVERSION: %q", q, questions)
		}
	}
}

func TestAnUnchangedUnsplitRunStartsAtMostOneGitProcessAndAsksGoNothing(t *testing.T) {
	dir := goCacheRepo(t, "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n")
	gitLog := spawnLogOf(t, "git")
	goLog := spawnLog(t)
	env := goCacheEnv(t, dir)
	runJSONCLI(t, env, "run", "--json")
	for _, l := range []string{gitLog, goLog} {
		if err := os.Remove(l); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	runJSONCLI(t, env, "run", "--json")
	lines := func(path string) []string {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	wantGit := 9
	if runtime.GOOS == "linux" {
		wantGit = 0
	}
	if git := lines(gitLog); len(git) > wantGit {
		t.Fatalf("an unchanged unsplit run started git %d times, want at most %d (on Linux only the prefix: the tree is read in process): %q", len(git), wantGit, git)
	}
	var questions int
	for _, l := range lines(goLog) {
		if !strings.HasPrefix(l, "test ") {
			questions++
		}
	}
	if questions != 0 {
		t.Fatalf("a warm run asked go %d questions, want none: the go env -json answer is cached: %q", questions, lines(goLog))
	}
}

func TestAnUnchangedPlanAsksGoOnlyForItsListingAndWritesTheSamePlan(t *testing.T) {
	dir := goCacheRepo(t, "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, shards: 2}\n")
	goLog := spawnLog(t)
	env := goCacheEnv(t, dir)
	plan := filepath.Join(dir, ".shinsoku", "plan.json")
	read := func() string {
		data, err := os.ReadFile(plan)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	cli(t, env, "plan", "test", "--shards", "2", "--json")
	first := read()
	if err := os.Remove(goLog); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	cli(t, env, "plan", "test", "--shards", "2", "--json")
	data, _ := os.ReadFile(goLog)
	asked := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "list ") {
		t.Fatalf("an unchanged plan asked go %q, want only its package listing: the cached go env -json answers the rest", asked)
	}
	if second := read(); second != first {
		t.Fatalf("a plan from the caches differs from the plan go answered:\n%s\n%s", first, second)
	}
}
