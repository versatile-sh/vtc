package app_test

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/split/jest"
)

func TestJestUsage(t *testing.T) {
	env := newEnv(t, t.TempDir())
	help := cli(t, env, "jest")
	if help.code != app.ExitOK || !strings.Contains(help.stdout, "usage: shinsoku jest") {
		t.Fatalf("jest help: %d\n%s%s", help.code, help.stdout, help.stderr)
	}
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"jest", "run", "--workers", "2", "--shard", "1/2"}, "--workers"},
		{[]string{"jest", "run", "--shard", "0/3"}, "--shard"},
		{[]string{"jest", "run", "--shard", "3/2"}, "--shard"},
		{[]string{"jest", "run", "--shard", "abc"}, "--shard"},
		{[]string{"jest", "run", "--workers", "1", "--junit", "out.xml", "--", "--reporters=default"}, "--reporters"},
		{[]string{"jest", "run", "--workers", "1", "--", "--json"}, "--json"},
		{[]string{"jest", "run", "--workers", "1", "--", "tests/a.test.js"}, "not a flag"},
		{[]string{"jest", "check"}, "jest check"},
		{[]string{"jest", "times"}, "jest times"},
	}
	for _, c := range cases {
		r := cli(t, env, c.args...)
		if r.code != app.ExitUsage || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%v: exit %d\nstderr: %s\nstdout: %s", c.args, r.code, r.stderr, r.stdout)
		}
	}
}

func jestReady(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("short mode: skipping the Jest install")
	}
	for _, name := range []string{"node", "npx", "npm"} {
		if _, err := exec.LookPath(name); err != nil || os.Getenv("SHINSOKU_SKIP_JEST_E2E") != "" {
			t.Skipf("%s is not installed or SHINSOKU_SKIP_JEST_E2E is set", name)
		}
	}
}

func jestFixture() string {
	return filepath.Join("..", "split", "jest", "testdata", "project")
}

func copyJestFixture(dst string) error {
	root := jestFixture()
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}

func jestProject(t *testing.T) (app.Env, string) {
	t.Helper()
	jestReady(t)
	dir := t.TempDir()
	if err := copyJestFixture(dir); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "npm", "ci", "--no-fund", "--no-audit", "--ignore-scripts")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("npm ci: %v\n%s", err, out)
	}
	return newEnv(t, dir), dir
}

func jestLine(stdout, prefix string) string {
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

func TestJestRunWorkersFailsAndProves(t *testing.T) {
	env, dir := jestProject(t)
	junitPath := filepath.Join(dir, "out", "junit.xml")
	summaryPath := filepath.Join(dir, "out", "s.md")
	got := cli(t, env, "jest", "run", "--workers", "3", "--junit", "out/junit.xml", "--summary", "out/s.md")
	if got.code != app.ExitFail {
		t.Fatalf("run: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stdout, "every one of the") || !strings.Contains(got.stdout, "test files ran exactly once") {
		t.Fatalf("stdout:\n%s", got.stdout)
	}
	if !strings.Contains(got.stdout, "resources wall") {
		t.Fatalf("stdout:\n%s", got.stdout)
	}
	for _, n := range []string{"1", "2", "3"} {
		if _, err := os.Stat(filepath.Join(dir, ".shinsoku", "jest", n, "record.json")); err != nil {
			t.Errorf("record %s: %v", n, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".shinsoku", "jest-times.json")); err != nil {
		t.Fatalf("times file: %v", err)
	}
	summary, err := os.ReadFile(summaryPath)
	if err != nil || !strings.Contains(string(summary), "Jest failed:") || !strings.Contains(string(summary), "tests/broken.test.js") {
		t.Fatalf("summary %q %v", summary, err)
	}
	merged, err := os.ReadFile(junitPath)
	if err != nil {
		t.Fatal(err)
	}
	plain := plainJestJUnit(t, dir)
	if cases, failed := junitTally(t, dir, merged); cases != junitCount(t, dir, plain) || !maps.Equal(failed, junitFailures(t, dir, plain)) {
		t.Fatalf("junit cases %d failures %v\nplain cases %d failures %v", cases, failed, junitCount(t, dir, plain), junitFailures(t, dir, plain))
	}
}

func TestJestRunUsesRecordedTimes(t *testing.T) {
	env, _ := jestProject(t)
	first := cli(t, env, "jest", "run", "--workers", "2")
	if first.code != app.ExitFail || !strings.Contains(first.stdout, "test files ran exactly once") {
		t.Fatalf("first: %d\n%s%s", first.code, first.stdout, first.stderr)
	}
	second := cli(t, env, "jest", "run", "--workers", "2")
	if second.code != app.ExitFail || !strings.Contains(second.stdout, "test files ran exactly once") {
		t.Fatalf("second: %d\n%s%s", second.code, second.stdout, second.stderr)
	}
	if strings.Contains(second.stdout, "0 files timed") || !strings.Contains(second.stdout, "files timed") {
		t.Fatalf("times were not used:\n%s", second.stdout)
	}
}

func TestJestShardCheckAndMerge(t *testing.T) {
	env, _ := jestProject(t)
	workers := cli(t, env, "jest", "run", "--workers", "2", "--junit", "out/workers.xml", "--summary", "out/workers.md")
	if workers.code != app.ExitFail {
		t.Fatalf("workers: %d\n%s%s", workers.code, workers.stdout, workers.stderr)
	}
	fresh, dir2 := jestProject(t)
	var shardFail bool
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, fresh, "jest", "run", "--shard", spec)
		if r.code == app.ExitFail {
			shardFail = true
		} else if r.code != app.ExitOK {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
	}
	if !shardFail {
		t.Fatal("neither shard failed the broken test")
	}
	check := cli(t, fresh, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2", "--junit", "out/junit.xml", "--summary", "out/s.md")
	if check.code != app.ExitFail {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if jestLine(check.stdout, "check    ") != jestLine(workers.stdout, "check    ") || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("workers:\n%s\ncheck:\n%s", workers.stdout, check.stdout)
	}
	summary, err := os.ReadFile(filepath.Join(dir2, "out", "s.md"))
	if err != nil || !strings.Contains(string(summary), "Jest failed:") || !strings.Contains(string(summary), "tests/broken.test.js") {
		t.Fatalf("summary %q %v", summary, err)
	}
	merged := filepath.Join(dir2, "out", "times.json")
	r := cli(t, fresh, "jest", "times", "merge", ".shinsoku/jest/1", ".shinsoku/jest/2", "--out", "out/times.json")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "merged into") {
		t.Fatalf("merge: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(merged); err != nil {
		t.Fatal(err)
	}
}

func TestJestCheckGuards(t *testing.T) {
	env, dir := jestProject(t)
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec)
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
	}
	report, files := oneJestReport(t, dir)
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}
	missing := cli(t, env, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2")
	if missing.code == app.ExitOK || !strings.Contains(missing.stdout, "FAIL") {
		t.Fatalf("missing report: %d\n%s%s", missing.code, missing.stdout, missing.stderr)
	}
	for _, file := range files {
		if !strings.Contains(missing.stdout, file) {
			t.Errorf("missing report did not name %s\n%s", file, missing.stdout)
		}
	}

	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec)
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("reshard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
	}
	if err := os.RemoveAll(filepath.Join(dir, ".shinsoku", "jest", "2")); err != nil {
		t.Fatal(err)
	}
	gone := cli(t, env, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2")
	if gone.code == app.ExitOK || !strings.Contains(gone.stdout+gone.stderr, "has no record") {
		t.Fatalf("deleted dir: %d\n%s%s", gone.code, gone.stdout, gone.stderr)
	}
	only := cli(t, env, "jest", "check", ".shinsoku/jest/1")
	if only.code == app.ExitOK || !strings.Contains(only.stdout+only.stderr, "has no record") {
		t.Fatalf("one shard: %d\n%s%s", only.code, only.stdout, only.stderr)
	}

	mismatch, _ := jestProject(t)
	if r := cli(t, mismatch, "jest", "run", "--shard", "1/2"); r.code != app.ExitOK && r.code != app.ExitFail {
		t.Fatalf("shard 1/2: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, mismatch, "jest", "run", "--shard", "2/3"); r.code != app.ExitOK && r.code != app.ExitFail {
		t.Fatalf("shard 2/3: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	bad := cli(t, mismatch, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2")
	text := bad.stdout + bad.stderr
	if bad.code == app.ExitOK || !strings.Contains(text, ".shinsoku/jest/1") || !strings.Contains(text, ".shinsoku/jest/2") || !strings.Contains(text, "different plans") {
		t.Fatalf("mismatch: %d\n%s", bad.code, text)
	}
}

func TestJestNonzeroExitWithPassingReports(t *testing.T) {
	env, dir := jestProject(t)
	pass := cli(t, env, "jest", "run", "--workers", "1", "--", "--testPathIgnorePatterns=broken")
	if pass.code != app.ExitOK || !strings.Contains(pass.stdout, "test files ran exactly once") {
		t.Fatalf("passing run: %d\n%s%s", pass.code, pass.stdout, pass.stderr)
	}
	record := filepath.Join(dir, ".shinsoku", "jest", "1", "record.json")
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	codes, ok := rec["exit_codes"].([]any)
	if !ok || len(codes) == 0 {
		t.Fatalf("exit_codes %#v", rec["exit_codes"])
	}
	codes[0] = 1
	rec["exit_codes"] = codes
	encoded, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	got := cli(t, env, "jest", "check", ".shinsoku/jest/1")
	if got.code != app.ExitFail || !strings.Contains(got.stdout, "exited nonzero") {
		t.Fatalf("nonzero: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stdout, "test files ran exactly once") {
		t.Fatalf("completeness dropped:\n%s", got.stdout)
	}
}

func plainJestJUnit(t *testing.T, dir string) []byte {
	t.Helper()
	outDir := filepath.Join(dir, "plain-junit")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "npx", "jest", "--reporters=jest-junit")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"JEST_JUNIT_OUTPUT_DIR="+outDir,
		"JEST_JUNIT_OUTPUT_NAME=junit.xml",
		"JEST_JUNIT_SUITE_NAME={filepath}",
	)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		t.Fatalf("plain jest: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(filepath.Join(outDir, "junit.xml"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func junitTally(t *testing.T, dir string, raw []byte) (int, map[string]int) {
	t.Helper()
	res, err := jest.ParseJUnit(dir, raw)
	if err != nil {
		t.Fatal(err)
	}
	failed := map[string]int{}
	n := 0
	for _, file := range res.Files {
		for _, test := range file.Tests {
			n++
			if test.Status == jest.StatusFailed {
				failed[file.Path+" "+test.Name]++
			}
		}
	}
	return n, failed
}

func junitCount(t *testing.T, dir string, raw []byte) int {
	t.Helper()
	n, _ := junitTally(t, dir, raw)
	return n
}

func junitFailures(t *testing.T, dir string, raw []byte) map[string]int {
	t.Helper()
	_, failed := junitTally(t, dir, raw)
	return failed
}

func oneJestReport(t *testing.T, dir string) (string, []string) {
	t.Helper()
	var found string
	var files []string
	root := filepath.Join(dir, ".shinsoku", "jest")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || found != "" {
			return err
		}
		name := d.Name()
		if !strings.HasPrefix(name, "report-") || !strings.HasSuffix(name, ".json") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		res, err := jest.ParseResults(dir, raw)
		if err != nil || len(res.Files) == 0 {
			return err
		}
		found = path
		for _, file := range res.Files {
			files = append(files, file.Path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == "" {
		t.Fatal("no jest report")
	}
	return found, files
}

func TestJestRunDefaultsToOneProcessAndProvesIt(t *testing.T) {
	env, dir := jestProject(t)
	got := cli(t, env, "jest", "run", "--junit", "out/junit.xml", "--summary", "out/s.md")
	if got.code != app.ExitFail || !strings.Contains(got.stdout, "in 1 process") || !strings.Contains(got.stdout, "test files ran exactly once") {
		t.Fatalf("default run: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	merged, err := os.ReadFile(filepath.Join(dir, "out", "junit.xml"))
	if err != nil {
		t.Fatal(err)
	}
	plain := plainJestJUnit(t, dir)
	if cases, failed := junitTally(t, dir, merged); cases != junitCount(t, dir, plain) || !maps.Equal(failed, junitFailures(t, dir, plain)) {
		t.Fatalf("junit cases %d failures %v\nplain cases %d failures %v", cases, failed, junitCount(t, dir, plain), junitFailures(t, dir, plain))
	}
	report := filepath.Join(dir, ".shinsoku", "jest", "1", "report-0.json")
	if err := os.WriteFile(report, []byte(`{"testResults":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := cli(t, env, "jest", "check", ".shinsoku/jest/1")
	if missing.code != app.ExitFail || !strings.Contains(missing.stdout, "FAIL") || !strings.Contains(missing.stdout, "tests/math.test.js") {
		t.Fatalf("emptied report: %d\n%s%s", missing.code, missing.stdout, missing.stderr)
	}
}

func TestJestRunKeepsJestsCacheInTheHostTempDir(t *testing.T) {
	host := t.TempDir()
	_, dir := jestProject(t)
	env := newEnv(t, dir, "TMPDIR="+host)
	if r := cli(t, env, "jest", "run"); r.code != app.ExitFail {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	caches, err := filepath.Glob(filepath.Join(host, "jest_*"))
	if err != nil || len(caches) == 0 {
		entries, _ := os.ReadDir(host)
		t.Fatalf("no Jest cache under the host temp dir %s: %v (entries %v)", host, err, entries)
	}
}
