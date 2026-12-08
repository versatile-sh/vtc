//go:build unix

package app_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func countingNode(t *testing.T) (string, string) {
	t.Helper()
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	count := filepath.Join(t.TempDir(), "node-starts")
	script := "#!/bin/sh\necho start >> '" + count + "'\nexec '" + nodePath + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, count
}

func nodeStarts(t *testing.T, count string) int {
	t.Helper()
	raw, err := os.ReadFile(count)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	_ = os.Remove(count)
	return strings.Count(string(raw), "start")
}

func TestJestShardRunsInOneNodeProcessAndStillProvesExactlyOnce(t *testing.T) {
	_, dir := jestProject(t)
	exe := filepath.Join(t.TempDir(), "shinsoku")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "github.com/versatile-sh/shinsoku/cmd/shinsoku")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	bin, count := countingNode(t)
	env := newEnv(t, dir, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env.Exe = exe

	whole := cli(t, env, "jest", "run")
	if whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	if n := nodeStarts(t, count); n != 1 {
		t.Fatalf("the whole run started node %d times, want 1 (no npx)", n)
	}
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec)
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
		if n := nodeStarts(t, count); n != 1 {
			t.Fatalf("shard %s started node %d times, want 1 (no listing pass, no npx)", spec, n)
		}
		shard := strings.SplitN(spec, "/", 2)[0]
		raw, err := os.ReadFile(filepath.Join(dir, ".shinsoku", "jest", shard, "record.json"))
		if err != nil {
			t.Fatal(err)
		}
		var rec struct {
			Invocations int `json:"invocations"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil || rec.Invocations != 1 {
			t.Fatalf("shard %s record: %s %v", spec, raw, err)
		}
	}
	check := cli(t, env, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2")
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if jestLine(check.stdout, "check    ") != jestLine(whole.stdout, "check    ") {
		t.Fatalf("shards and the whole run disagree:\nwhole:\n%s\ncheck:\n%s", whole.stdout, check.stdout)
	}
}
