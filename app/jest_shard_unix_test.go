//go:build unix

package app_test

import (
	"encoding/json"
	"fmt"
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
	bin, count := countingNode(t)
	env := newEnv(t, dir, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env.Exe = builtShinsoku(t)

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

func builtShinsoku(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "shinsoku")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "github.com/versatile-sh/shinsoku/cmd/shinsoku")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

func TestJestShardKeepsEmptyShardsGreenButNotAnEmptySelectionOrAFailedAssign(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtShinsoku(t)
	empty := cli(t, env, "jest", "run", "--shard", "7/7", "--out", "out/seven")
	if empty.code != app.ExitOK {
		t.Fatalf("an empty shard of a 6-file plan: %d\n%s%s", empty.code, empty.stdout, empty.stderr)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "out", "seven", "7", "record.json"))
	if err != nil || !strings.Contains(string(raw), `"empty": true`) {
		t.Fatalf("empty shard record: %s %v", raw, err)
	}
	none := cli(t, env, "jest", "run", "--shard", "1/2", "--out", "out/none", "--", "--testPathPatterns=no-such-test")
	if none.code == app.ExitOK {
		t.Fatalf("a selection with no tests passed:\n%s%s", none.stdout, none.stderr)
	}
	failing := filepath.Join(t.TempDir(), "assign")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env.Exe = failing
	broken := cli(t, env, "jest", "run", "--shard", "1/2", "--out", "out/broken")
	if broken.code == app.ExitOK || !strings.Contains(broken.stdout+broken.stderr, "before it asked for the plan") {
		t.Fatalf("a failed assign: %d\n%s%s", broken.code, broken.stdout, broken.stderr)
	}
}

func TestJestShardKeepsTheListingPathWhenTheProjectConfiguresASequencer(t *testing.T) {
	_, dir := jestProject(t)
	manifest := filepath.Join(dir, "package.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	configured := strings.Replace(string(raw), `"testEnvironment": "node",`, `"testEnvironment": "node", "testSequencer": "<rootDir>/seq.js",`, 1)
	if configured == string(raw) {
		t.Fatal("fixture package.json changed shape")
	}
	if err := os.WriteFile(manifest, []byte(configured), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seq.js"), []byte("module.exports = require('@jest/test-sequencer').default;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir)
	env.Exe = builtShinsoku(t)
	r := cli(t, env, "jest", "run", "--shard", "1/2")
	if r.code != app.ExitOK && r.code != app.ExitFail {
		t.Fatalf("shard: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(r.stdout, "files in 2 shards\n") || strings.Contains(r.stdout, "in 1 process") {
		t.Fatalf("one-process path ran with a configured sequencer:\n%s", r.stdout)
	}
}
func replays(t *testing.T, stdout string) int {
	t.Helper()
	line := jestLine(stdout, "cache    ")
	if line == "" {
		return 0
	}
	var shard, n int
	if _, err := fmt.Sscanf(line, "cache    shard %d replays %d", &shard, &n); err != nil {
		t.Fatalf("cache line %q: %v", line, err)
	}
	return n
}

func TestJestShardReplaysPassingFilesAndRerunsWhatAChangedImportReaches(t *testing.T) {
	_, dir := jestProject(t)
	bin, count := countingNode(t)
	env := newEnv(t, dir, "CI=true", "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env.Exe = builtShinsoku(t)
	run := func(label string) (int, string) {
		t.Helper()
		r := cli(t, env, "jest", "run", "--shard", "1/1", "--level", "file")
		if r.code != app.ExitFail {
			t.Fatalf("%s: %d\n%s%s", label, r.code, r.stdout, r.stderr)
		}
		if n := nodeStarts(t, count); n != 1 {
			t.Fatalf("%s started node %d times, want 1", label, n)
		}
		check := cli(t, env, "jest", "check", ".shinsoku/jest/1")
		if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
			t.Fatalf("%s check: %d\n%s%s", label, check.code, check.stdout, check.stderr)
		}
		return replays(t, r.stdout), jestLine(check.stdout, "check    ")
	}
	cold, want := run("cold")
	if cold != 0 {
		t.Fatalf("the cold run replayed %d files from an empty cache", cold)
	}
	warm, got := run("warm")
	if warm == 0 || got != want {
		t.Fatalf("warm run replayed %d files; check %q, want %q", warm, got, want)
	}
	text := filepath.Join(dir, "src", "text.js")
	f, err := os.OpenFile(text, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n// edited\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	edited, got := run("edited")
	if edited == 0 || edited >= warm || got != want {
		t.Fatalf("after editing src/text.js the run replayed %d files (warm %d); check %q, want %q", edited, warm, got, want)
	}
}

func TestJestAffectedRunsOnlyTheFilesAChangedModuleReachesAndPassesWhenNoneDo(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtShinsoku(t)
	commitAll(t, dir, "node_modules/\ncoverage/\n.shinsoku/\n")
	none := cli(t, env, "jest", "run", "--affected", "--base", "HEAD")
	if none.code != app.ExitOK || !strings.Contains(none.stdout, "affected 0 of 6 test files") {
		t.Fatalf("an unchanged tree: %d\n%s%s", none.code, none.stdout, none.stderr)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "text.js"), append(mustRead(t, filepath.Join(dir, "src", "text.js")), "\n// edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--since", "HEAD", "--shard", spec, "--level", "file")
		if r.code != app.ExitOK || !strings.Contains(r.stdout, "affected 3 of 6 test files") {
			t.Fatalf("shard %s after editing src/text.js: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
	}
	check := cli(t, env, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2")
	if check.code != app.ExitOK || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	var plan struct {
		Files []string `json:"Files"`
	}
	if err := json.Unmarshal(mustRead(t, filepath.Join(dir, ".shinsoku", "jest", "1", "plan.json")), &plan); err != nil {
		t.Fatal(err)
	}
	if want := []string{"tests/mixed.test.js", "tests/text.test.js", "tests/tiny.test.js"}; strings.Join(plan.Files, " ") != strings.Join(want, " ") {
		t.Fatalf("planned %q, want the three files that import src/text.js: %q", plan.Files, want)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
