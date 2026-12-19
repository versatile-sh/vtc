//go:build unix

package app_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/jest"
	"github.com/versatile-sh/vtc/internal/timing"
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
	env.Exe = builtVtc(t)

	whole := cli(t, env, "jest", "run")
	if whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	if n := nodeStarts(t, count); n != 1 {
		t.Fatalf("the whole run started node %d times, want 1 (no npx)", n)
	}
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec, "--level", "file")
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
		if n := nodeStarts(t, count); n != 1 {
			t.Fatalf("shard %s started node %d times, want 1 (no listing pass, no npx)", spec, n)
		}
		shard := strings.SplitN(spec, "/", 2)[0]
		raw, err := os.ReadFile(filepath.Join(dir, ".vtc", "jest", shard, "record.json"))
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
	check := cli(t, env, "jest", "check", ".vtc/jest/1", ".vtc/jest/2")
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if jestLine(check.stdout, "check    ") != jestLine(whole.stdout, "check    ") {
		t.Fatalf("shards and the whole run disagree:\nwhole:\n%s\ncheck:\n%s", whole.stdout, check.stdout)
	}
}

func builtVtc(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "vtc")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "github.com/versatile-sh/vtc/cmd/vtc")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

func TestJestShardKeepsEmptyShardsGreenButNotAnEmptySelectionOrAFailedAssign(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtVtc(t)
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
	env.Exe = builtVtc(t)
	r := cli(t, env, "jest", "run", "--shard", "1/2")
	if r.code != app.ExitOK && r.code != app.ExitFail {
		t.Fatalf("shard: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(r.stdout, "files in 2 shards\n") || strings.Contains(r.stdout, "in 1 process") {
		t.Fatalf("one-process path ran with a configured sequencer:\n%s", r.stdout)
	}
}

func TestJestShardReportsEachTestOfACutFileOnceInItsJUnit(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtVtc(t)
	if whole := cli(t, env, "jest", "run", "--", "--maxWorkers=2"); whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	for _, spec := range []string{"1/2", "2/2"} {
		n := strings.SplitN(spec, "/", 2)[0]
		r := cli(t, env, "jest", "run", "--shard", spec, "--level", "test", "--cut-start", "0", "--junit", "out/shard-"+n+".xml", "--", "--maxWorkers=2")
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
	}
	check := cli(t, env, "jest", "check", ".vtc/jest/1", ".vtc/jest/2", "--junit", "out/all.xml")
	if check.code != app.ExitFail {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	parts, err := filepath.Glob(filepath.Join(dir, ".vtc", "jest", "*", "junit-*.xml"))
	if err != nil || len(parts) < 3 {
		t.Fatalf("junit parts %q %v: slow.test.js was not cut", parts, err)
	}
	ran, skipped := 0, 0
	for _, part := range parts {
		r, s := slowCases(string(mustRead(t, part)))
		ran, skipped = ran+r, skipped+s
	}
	if ran != 6 || skipped != 0 {
		t.Fatalf("the 6 tests of the cut tests/slow.test.js appear %d times run and %d times skipped across the shards' JUnit", ran, skipped)
	}
	if r, s := slowCases(string(mustRead(t, filepath.Join(dir, "out", "all.xml")))); r != 6 || s != 0 {
		t.Fatalf("merged JUnit has %d run and %d skipped slow cases, want 6 and 0", r, s)
	}
}

func TestJestShardHoldingOnlyCutGroupsStillReportsEveryTestOnce(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtVtc(t)
	whole := cli(t, env, "jest", "run")
	if whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	units := []timing.Result{{Unit: "tests/slow.test.js", Milliseconds: 6000, Pass: true}}
	for i := range 6 {
		units = append(units, timing.Result{Unit: jest.TestID("tests/slow.test.js", fmt.Sprintf("slow spins %d (a+b)", i)), Milliseconds: 1000, Pass: true})
	}
	for _, f := range []string{"broken", "math", "mixed", "text", "tiny"} {
		units = append(units, timing.Result{Unit: "tests/" + f + ".test.js", Milliseconds: 10, Pass: true})
	}
	var times timing.File
	if err := times.Record(timing.Run{At: time.Unix(1, 0), Units: units}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(times)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "times.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var records []string
	for i := 1; i <= 6; i++ {
		r := cli(t, env, "jest", "run", "--shard", fmt.Sprintf("%d/6", i), "--times", "times.json", "--level", "test", "--cut-start", "0", "--", "--maxWorkers=1")
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %d: %d\n%s%s", i, r.code, r.stdout, r.stderr)
		}
		records = append(records, filepath.Join(".vtc", "jest", strconv.Itoa(i)))
	}
	var plan jest.Plan
	if err := json.Unmarshal(mustRead(t, filepath.Join(dir, ".vtc", "jest", "1", "plan.json")), &plan); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan.Shards, func(s jest.Shard) bool { return plan.EmptyShard(s.Index) && len(s.Units) > 0 }) {
		t.Fatalf("no shard holds only cut groups: %+v", plan.Shards)
	}
	check := cli(t, env, append([]string{"jest", "check"}, records...)...)
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if jestLine(check.stdout, "check    ") != jestLine(whole.stdout, "check    ") {
		t.Fatalf("shards and the whole run disagree:\nwhole:\n%s\ncheck:\n%s", whole.stdout, check.stdout)
	}
}

func slowCases(doc string) (ran, skipped int) {
	for _, c := range strings.Split(doc, "<testcase")[1:] {
		open, _, _ := strings.Cut(c, ">")
		if !strings.Contains(open, "spins ") {
			continue
		}
		if strings.HasSuffix(open, "/") {
			ran++
			continue
		}
		body, _, _ := strings.Cut(c, "</testcase>")
		if strings.Contains(body, "<skipped") {
			skipped++
		} else {
			ran++
		}
	}
	return ran, skipped
}

func mustGlob(t *testing.T, pattern string) []string {
	t.Helper()
	paths, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return paths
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
	if err := os.Remove(filepath.Join(dir, "tests", "broken.test.js")); err != nil {
		t.Fatal(err)
	}
	bin, count := countingNode(t)
	env := newEnv(t, dir, "CI=true", "VTC_RESULT_CACHE=on", "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env.Exe = builtVtc(t)
	run := func(label string) (int, string) {
		t.Helper()
		r := cli(t, env, "jest", "run", "--shard", "1/1", "--level", "file")
		if r.code != app.ExitOK {
			t.Fatalf("%s: %d\n%s%s", label, r.code, r.stdout, r.stderr)
		}
		if n := nodeStarts(t, count); n != 1 {
			t.Fatalf("%s started node %d times, want 1", label, n)
		}
		check := cli(t, env, "jest", "check", ".vtc/jest/1")
		if check.code != app.ExitOK || !strings.Contains(check.stdout, "test files ran exactly once") {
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
	env.Exe = builtVtc(t)
	commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n")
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
	check := cli(t, env, "jest", "check", ".vtc/jest/1", ".vtc/jest/2")
	if check.code != app.ExitOK || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	var plan struct {
		Files []string `json:"Files"`
	}
	if err := json.Unmarshal(mustRead(t, filepath.Join(dir, ".vtc", "jest", "1", "plan.json")), &plan); err != nil {
		t.Fatal(err)
	}
	if want := []string{"tests/mixed.test.js", "tests/text.test.js", "tests/tiny.test.js"}; strings.Join(plan.Files, " ") != strings.Join(want, " ") {
		t.Fatalf("planned %q, want the three files that import src/text.js: %q", plan.Files, want)
	}
}

func TestJestAffectedRunsATestThatMayReadTheChangeWithoutImportingIt(t *testing.T) {
	env, dir := passingJestProject(t)
	writeJestFile(t, dir, "src/rows.js", "module.exports = [1]\n")
	writeJestFile(t, dir, "tests/rows.test.js", "const rows = require('../src/rows')\ntest('rows', () => { expect(rows.length).toBeGreaterThan(0) })\n")
	writeJestFile(t, dir, "tests/reads.test.js", "test('reads', () => { expect(require('fs').readFileSync('src/rows.js', 'utf8')).not.toContain('2') })\n")
	commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n")
	writeJestFile(t, dir, "src/rows.js", "module.exports = [1, 2]\n")
	r := cli(t, env, "jest", "run", "--affected", "--base", "HEAD")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "affected 2 of 7 test files") || !strings.Contains(r.stdout, "1 more may read files") {
		t.Fatalf("a test reads the changed file: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestJestAffectedCountsWhatTheConfigLoadsAndWhatGitIgnores(t *testing.T) {
	env, dir := twoPlainTests(t)
	above := filepath.Join(dir, "packages", "a")
	for name, body := range map[string]string{
		"jest.base.js": "module.exports = { transform: {}, globals: { N: require('./part').n } }\n", "part.js": "exports.n = 1\n", "gen/made.js": "module.exports = 1\n",
		"packages/a/package.json": "{}\n", "packages/a/package-lock.json": "{}\n", "packages/a/jest.config.js": "module.exports = { ...require('../../jest.base') }\n",
		"packages/a/plain.test.js": "test('plain', () => { expect(1).toBe(1) })\n", "packages/a/part.test.js": "test('part', () => { expect(require('../../part').n).toBeGreaterThan(0) })\n",
		"packages/a/global.test.js": "test('global', () => { expect(N).toBe(1) })\n", "packages/a/made.test.js": "test('made', () => { expect(require('../../gen/made')).toBe(1) })\n",
	} {
		writeJestFile(t, dir, name, body)
	}
	commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\ngen/\n")
	env.Dir = above
	run := func(want string, code int) {
		t.Helper()
		r := cli(t, env, "jest", "run", "--affected", "--base", "HEAD")
		if r.code != code || !strings.Contains(r.stdout, want) {
			t.Fatalf("want %q and %d, got %d\n%s%s", want, code, r.code, r.stdout, r.stderr)
		}
	}
	run("affected 1 of 4 test files: no change reaches the import graph, 1 more import a file git ignores", app.ExitOK)
	writeJestFile(t, dir, "gen/made.js", "module.exports = 2\n")
	run("affected 1 of 4 test files", app.ExitFail)
	writeJestFile(t, dir, "gen/made.js", "module.exports = 1\n")
	writeJestFile(t, dir, "part.js", "exports.n = 2\n")
	run("every test file runs: ../../part.js, which the Jest config loads, changed", app.ExitFail)
}

func TestJestAffectedRunsATestWhosePackageMayReadTheChangeAndAllAfterAnEditInNodeModules(t *testing.T) {
	env, dir := twoPlainTests(t)
	for name, body := range map[string]string{
		"node_modules/rd/package.json": `{"name":"rd","main":"i.js"}`, "node_modules/rd/i.js": "module.exports = (f) => require('fs').readFileSync(f, 'utf8')\n",
		"src/x.js": "module.exports = 1\n", "tests/x.test.js": "test('x', () => { expect(require('../src/x')).toBeGreaterThan(0) })\n",
		"tests/reads.test.js": "test('reads', () => { expect(require('rd')('src/x.js')).toContain('1') })\n",
	} {
		writeJestFile(t, dir, name, body)
	}
	writeJestFile(t, dir, "node_modules/.package-lock.json", "{}\n")
	commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n")
	writeJestFile(t, dir, "src/x.js", "module.exports = 2\n")
	run := func(want string) {
		t.Helper()
		r := cli(t, env, "jest", "run", "--affected", "--base", "HEAD")
		if r.code != app.ExitFail || !strings.Contains(r.stdout, want) {
			t.Fatalf("want %q and a failure, got %d\n%s%s", want, r.code, r.stdout, r.stderr)
		}
	}
	run("affected 2 of 4 test files: 1 of 4 tests reach the change, 1 more may read files")
	writeJestFile(t, dir, "src/x.js", "module.exports = 1\n")
	writeJestFile(t, dir, "node_modules/rd/i.js", "module.exports = () => ''\n")
	run("affected 4 of 4 test files: every test file runs: node_modules/rd/i.js is newer than the install record")
}

func TestJestAffectedRunsEveryFileWhenVtcCannotTellWhatAnImportNames(t *testing.T) {
	for name, c := range map[string]struct{ config, file, body, want string }{
		"a resolver":              {"resolver: '<rootDir>/part.js'", "part.js", "module.exports = (r, o) => o.defaultResolver(r === './x' ? './y' : r, o)\n", "a custom resolver decides"},
		"a package of the config": {"testTimeout: require('babel-plugin-rd') ? 5000 : 1", "part.js", "module.exports = 1\n", "the package babel-plugin-rd, which the Jest config runs, may read the change"},
		"a Babel plugin": {
			"transform: { '\\\\.js$': 'babel-jest' }", "babel.config.js", "module.exports = { plugins: ['rd'] }\n", "the package babel-plugin-rd, which the transform uses, may read the change",
		},
	} {
		t.Run(name, func(t *testing.T) {
			env, dir := twoPlainTests(t)
			manifest := strings.Replace(string(mustRead(t, filepath.Join(dir, "package.json"))), `"jest": {`, `"unused": {`, 1)
			for file, body := range map[string]string{
				"package.json": manifest, "jest.config.js": "module.exports = { transform: {}, " + c.config + " }\n", c.file: c.body, "src/x.js": "module.exports = 1\n", "src/y.js": "module.exports = 1\n",
				"node_modules/babel-plugin-rd/package.json": `{"name":"babel-plugin-rd","main":"i.js"}`,
				"node_modules/babel-plugin-rd/i.js": "const n = () => Number(require('fs').readFileSync('src/y.js', 'utf8').match(/[0-9]/)[0])\n" +
					"module.exports = ({ types: t }) => ({ visitor: { Identifier(p) { if (p.node.name === 'WORD') p.replaceWith(t.numericLiteral(n())) } } })\n",
				"src/x.test.js": "test('x', () => { expect(require('./x')).toBe(1) })\n", "src/y.test.js": "test('y', () => { expect(require('./y')).toBeGreaterThan(0) })\n",
			} {
				writeJestFile(t, dir, file, body)
			}
			writeJestFile(t, dir, "node_modules/.package-lock.json", "{}\n")
			commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n")
			writeJestFile(t, dir, "src/y.js", "module.exports = 2\n")
			r := cli(t, env, "jest", "run", "--affected", "--base", "HEAD")
			if !strings.Contains(r.stdout, "affected 4 of 4 test files: every test file runs: ") || !strings.Contains(r.stdout, c.want) {
				t.Fatalf("%d\n%s%s", r.code, r.stdout, r.stderr)
			}
		})
	}
}

func TestJestAffectedRunsWhatNeitherGitNorTheImportsTell(t *testing.T) {
	env, dir := twoPlainTests(t)
	const environment = "const N = require('jest-environment-node').default\nconst x = require('./x')\nmodule.exports = class extends N { async setup() { await super.setup(); this.global.X = x } }\n"
	for name, body := range map[string]string{
		"x.js": "module.exports = 1\n", "y.js": "module.exports = 1\n", "tools/env.js": strings.Replace(environment, "./x", "../x", 1), ".env": "A=1\n",
		"tests/x.test.js": "test('x', () => { expect(require('../x')).toBeGreaterThan(0) })\n", "tests/y.test.js": "test('y', () => { expect(require('../y')).toBe(1) })\n",
		"tests/env.test.js": "/** @jest-environment ./tools/env.js */\ntest('env', () => { expect(X).toBe(1) })\n", "tests/dot.test.js": "test('dot', () => { expect(require('fs').readFileSync('.env', 'utf8')).toBe('A=1\\n') })\n",
	} {
		writeJestFile(t, dir, name, body)
	}
	commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n.env\n")
	git(t, dir, "update-index", "--assume-unchanged", "y.js")
	for _, c := range []struct{ file, before, after, fails string }{
		{"x.js", "module.exports = 1\n", "module.exports = 2\n", "tests/env.test.js"}, {"y.js", "module.exports = 1\n", "module.exports = 2\n", "tests/y.test.js"}, {".env", "A=1\n", "A=2\n", "tests/dot.test.js"},
	} {
		writeJestFile(t, dir, c.file, c.after)
		if r := cli(t, env, "jest", "run", "--affected", "--base", "HEAD"); r.code != app.ExitFail || !strings.Contains(r.stdout, "fail     "+c.fails+"\n") {
			t.Errorf("%s changed: %d\n%s%s", c.file, r.code, r.stdout, r.stderr)
		}
		writeJestFile(t, dir, c.file, c.before)
	}
	writeJestFile(t, dir, "tests/__snapshots__/gone.test.js.snap", cleanSnapshot)
	if r := cli(t, env, "jest", "run", "--affected", "--base", "HEAD"); r.code != app.ExitFail || !strings.Contains(r.stdout, "belongs to no file") {
		t.Errorf("a snapshot without its test: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestJestRunOnTheDefaultBranchItselfRunsEveryFile(t *testing.T) {
	env, dir := twoPlainTests(t)
	commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n")
	git(t, dir, "branch", "-M", "main")
	run := func(want string) {
		t.Helper()
		r := cli(t, env, "jest", "run", "--affected")
		if r.code != app.ExitOK || !strings.Contains(r.stdout, want) {
			t.Fatalf("want %q, got %d\n%s%s", want, r.code, r.stdout, r.stderr)
		}
	}
	run("affected 2 of 2 test files: every test file runs: main is the default branch itself, so there is no base to compare with")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "main")
	git(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	run("every test file runs: main is the default branch itself and holds nothing origin/main does not")
}

func TestJestRunSaysInWordsWhenNoTestRan(t *testing.T) {
	env, dir := twoPlainTests(t)
	commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n")
	git(t, dir, "branch", "-M", "main")
	git(t, dir, "checkout", "-q", "-b", "feature")
	run := func(want string, args ...string) {
		t.Helper()
		r := cli(t, env, append([]string{"jest", "run"}, args...)...)
		if r.code != app.ExitOK || !strings.Contains(r.stdout, want) {
			t.Fatalf("want %q, got %d\n%s%s", want, r.code, r.stdout, r.stderr)
		}
	}
	run("\nNO TEST RAN: no test file reaches the change", "--affected")
	for range 2 {
		run("plan     2 files in 1 shard", "--all", "--shard", "1/1")
	}
	run("\nNO TEST RAN: the passes of 2 test files come from earlier runs", "--all", "--shard", "1/1")
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestJestShardCutsTheFileThatOutweighsItsWorkersShareAndStillMatchesTheWholeRun(t *testing.T) {
	env, _ := jestProject(t)
	env.Exe = builtVtc(t)
	whole := cli(t, env, "jest", "run", "--", "--maxWorkers=2")
	if whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	var cut bool
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec, "--level", "test", "--cut-start", "0", "--", "--maxWorkers=2")
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
		cut = cut || strings.Contains(r.stdout, "cut      shard")
		if strings.Contains(r.stdout, "cut      shard") && len(mustGlob(t, filepath.Join(env.Dir, ".vtc", "jest", strings.SplitN(spec, "/", 2)[0], "log-*.txt"))) == 0 {
			t.Fatalf("shard %s ran its groups without their own logs", spec)
		}
	}
	if !cut {
		t.Fatal("tests/slow.test.js, six times the rest, was not cut across the shards")
	}
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec, "--level", "test", "--cut-start", "1h", "--", "--maxWorkers=2")
		if strings.Contains(r.stdout, "cut      shard") {
			t.Fatalf("shard %s cut a file whose cut saves less than its --cut-start:\n%s", spec, r.stdout)
		}
		plan := string(mustRead(t, filepath.Join(env.Dir, ".vtc", "jest", strings.SplitN(spec, "/", 2)[0], "plan.json")))
		if !strings.Contains(plan, "tests/slow.test.js runs whole: cutting it saves") {
			t.Fatalf("shard %s plan has no note for the file it kept whole:\n%s", spec, plan)
		}
	}
	check := cli(t, env, "jest", "check", ".vtc/jest/1", ".vtc/jest/2")
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if jestLine(check.stdout, "check    ") != jestLine(whole.stdout, "check    ") {
		t.Fatalf("cut shards and the whole run disagree:\nwhole:\n%s\ncheck:\n%s", whole.stdout, check.stdout)
	}
}

func TestJestRunRunsEveryFileUnlessAffectedNarrowsIt(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtVtc(t)
	commitAll(t, dir, "node_modules/\ncoverage/\n.vtc/\n")
	git(t, dir, "checkout", "-q", "-b", "feature")
	text := filepath.Join(dir, "src", "text.js")
	if err := os.WriteFile(text, append(mustRead(t, text), "\n// edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"--all"}, {"--shard", "1/1"}} {
		r := cli(t, env, append([]string{"jest", "run"}, args...)...)
		if r.code != app.ExitFail || strings.Contains(r.stdout, "affected ") || !strings.Contains(r.stdout, "plan     6 files in 1 ") {
			t.Fatalf("jest run %v: %d\n%s%s", args, r.code, r.stdout, r.stderr)
		}
	}
	changed := cli(t, env, "jest", "run", "--affected")
	if changed.code != app.ExitOK || !strings.Contains(changed.stdout, "affected 3 of 6 test files") {
		t.Fatalf("--affected after editing src/text.js: %d\n%s%s", changed.code, changed.stdout, changed.stderr)
	}
	both := cli(t, env, "jest", "run", "--all", "--affected")
	if both.code != app.ExitUsage || !strings.Contains(both.stderr, "--all") {
		t.Fatalf("--all with --affected: %d\n%s", both.code, both.stderr)
	}
}
