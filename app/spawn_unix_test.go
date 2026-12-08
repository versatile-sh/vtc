//go:build unix

package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func spawnLog(t *testing.T) string {
	t.Helper()
	needGo(t)
	real, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	dir, log := t.TempDir(), filepath.Join(t.TempDir(), "spawns.log")
	script := "#!/bin/sh\necho \"$@\" >> '" + log + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestAnUnchangedSplitRunStartsGoWithNothingButItsShardCommandsAndSixQuestions(t *testing.T) {
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, shards: 2, tests: true, overhead: 1ms}\n"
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
	if len(questions) > 6 {
		t.Fatalf("an unchanged run asked go %d questions, want at most 6 (GOFLAGS three times, env -json for the inputs, list, list of test files): %q", len(questions), questions)
	}
	for _, q := range questions {
		if strings.HasPrefix(q, "version") {
			t.Fatalf("go version started on its own: go env -json already carries GOVERSION: %q", questions)
		}
	}
}
