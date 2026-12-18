//go:build unix

package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

const setsExitCode = "const real = process.constructor.constructor('return process')()\ntest('code', () => { real[['exit', 'Code'].join('')] = 3; expect(1).toBe(1) })\n"

func jestShard(t *testing.T, env app.Env, what string, code int, args ...string) string {
	t.Helper()
	r := cli(t, env, append([]string{"jest", "run", "--shard", "1/1", "--level", "file"}, args...)...)
	if r.code != code {
		t.Fatalf("%s ended %d, want %d\n%s%s", what, r.code, code, r.stdout, r.stderr)
	}
	return r.stdout
}

func twoPlainTests(t *testing.T) (app.Env, string) {
	t.Helper()
	env, dir := passingJestProject(t)
	for _, p := range mustGlob(t, filepath.Join(dir, "tests", "*.test.js")) {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a", "b"} {
		writeJestFile(t, dir, "tests/"+name+".test.js", "test('"+name+"', () => { expect(1).toBe(1) })\n")
	}
	return env, dir
}

func TestARunJestFailsWithoutAFailedTestIsNeverReplayed(t *testing.T) {
	env, dir := twoPlainTests(t)
	writeJestFile(t, dir, "tests/code.test.js", setsExitCode)
	var outs []string
	for i := range 3 {
		outs = append(outs, jestShard(t, env, fmt.Sprintf("run %d", i+1), app.ExitFail, "--", "-i"))
	}
	for i, out := range outs {
		if replays(t, out) != 0 || !strings.Contains(out, "note     jest did not end clean (exit 3)") {
			t.Errorf("run %d kept a result of a run Jest failed:\n%s", i+1, out)
		}
	}
}

func TestAFailedTestDoesNotHideWhatElseFailedTheRun(t *testing.T) {
	env, dir := twoPlainTests(t)
	writeJestFile(t, dir, "tests/code.test.js", setsExitCode)
	writeJestFile(t, dir, "tests/bad.test.js", "test('bad', () => { expect(1).toBe(2) })\n")
	jestShard(t, env, "with a failed test", app.ExitFail, "--", "-i")
	writeJestFile(t, dir, "tests/bad.test.js", "test('bad', () => { expect(1).toBe(1) })\n")
	for range 2 {
		jestShard(t, env, "with the test mended", app.ExitFail, "--", "-i")
	}
}

func TestAResultIsForgottenWhenTheLastRunOfItsStateEndedBadly(t *testing.T) {
	env, dir := twoPlainTests(t)
	const good = "test('other', () => { expect(1).toBe(1) })\n"
	writeJestFile(t, dir, "tests/other.test.js", good)
	jestShard(t, env, "the first run", app.ExitOK, "--", "-i")
	if out := jestShard(t, env, "the second run", app.ExitOK, "--", "-i"); replays(t, out) != 3 {
		t.Fatalf("want every file replayed:\n%s", out)
	}
	writeJestFile(t, dir, "tests/other.test.js", setsExitCode)
	jestShard(t, env, "the run that ends badly", app.ExitFail, "--", "-i")
	writeJestFile(t, dir, "tests/other.test.js", good)
	if out := jestShard(t, env, "the first state again", app.ExitOK, "--", "-i"); replays(t, out) != 1 {
		t.Fatalf("a file replayed in the run that ended badly must run again:\n%s", out)
	}
}

func TestJestRunsEveryTimeWhatItsConfigLeavesOpen(t *testing.T) {
	for name, c := range map[string]struct{ config, file, before, after string }{
		"globalTeardown": {"globalTeardown: './down.js'", "strict", "", "on\n"},
		"a reporter":     {"reporters: ['default', './part.js']", "part.js", "module.exports = class {}\n", "module.exports = class { getLastError() { return new Error('no') } }\n"},
		"coverage": {
			"collectCoverage: true, coverageThreshold: { global: { lines: 50 } }, collectCoverageFrom: ['extra/**']", "extra/x.js", "", "exports.a = () => {\n  const b = 1\n  return b\n}\n",
		},
		"the test environment": {
			"testEnvironment: './env.js'", "part.js", "module.exports = false\n", "module.exports = true\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			env, dir := twoPlainTests(t)
			manifest := strings.Replace(string(mustRead(t, filepath.Join(dir, "package.json"))), `"jest": {`, `"unused": {`, 1)
			writeJestFile(t, dir, "package.json", manifest)
			writeJestFile(t, dir, "env.js", "const N = require('jest-environment-node').default\nconst bad = require('./part')\nmodule.exports = class extends N { async teardown() { await super.teardown(); if (bad === true) throw new Error('env') } }\n")
			writeJestFile(t, dir, "jest.config.js", "module.exports = { transform: {}, "+c.config+" }\n")
			writeJestFile(t, dir, "down.js", "module.exports = async () => { if (require('fs').readFileSync('strict', 'utf8') !== '') throw new Error('down') }\n")
			writeJestFile(t, dir, c.file, c.before)
			for range 2 {
				jestShard(t, env, "before the change", app.ExitOK)
			}
			writeJestFile(t, dir, c.file, c.after)
			for range 2 {
				jestShard(t, env, "after the change", app.ExitFail)
			}
		})
	}
}

func TestAJestFileThatAsksAServerRunsEveryTime(t *testing.T) {
	env, dir := twoPlainTests(t)
	var down atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	writeJestFile(t, dir, "tests/asks.test.js", "test('asks', async () => { expect((await fetch('"+server.URL+"')).status).toBe(200) })\n")
	for range 2 {
		jestShard(t, env, "the server answers", app.ExitOK)
	}
	down.Store(true)
	jestShard(t, env, "the server fails", app.ExitFail)
}

func TestAJestFileWhosePackageReadsFilesRunsEveryTime(t *testing.T) {
	env, dir := twoPlainTests(t)
	for name, body := range map[string]string{
		"node_modules/rd/package.json": `{"name":"rd","main":"i.js"}`, "node_modules/rd/i.js": "module.exports = (f) => require('fs').readFileSync(f, 'utf8')\n",
		"tests/reads.test.js": "test('reads', () => { expect(require('rd')('data.txt')).toBe('one') })\n", "data.txt": "one",
	} {
		writeJestFile(t, dir, name, body)
	}
	for range 2 {
		if out := jestShard(t, env, "before the change", app.ExitOK); replays(t, out) > 2 {
			t.Fatalf("the file whose package reads files was replayed:\n%s", out)
		}
	}
	writeJestFile(t, dir, "data.txt", "two")
	jestShard(t, env, "after the change", app.ExitFail)
}

func TestAJestFileThatReadsVariablesByABuiltNameRunsEveryTimeAndAWholeRefusalIsSaid(t *testing.T) {
	env, dir := twoPlainTests(t)
	writeJestFile(t, dir, "tests/env.test.js", "test('env', () => { expect(Object.keys(process.env).filter((k) => k.startsWith('CIRCLE_'))).toEqual([]) })\n")
	for range 2 {
		jestShard(t, env, "without the variable", app.ExitOK)
	}
	env.Environ = append(env.Environ, "CIRCLE_SHA1=x")
	jestShard(t, env, "with the variable", app.ExitFail)
	if err := os.Remove(filepath.Join(dir, "tests", "env.test.js")); err != nil {
		t.Fatal(err)
	}
	if out := jestShard(t, env, "with coverage", app.ExitOK, "--", "--coverage"); !strings.Contains(out, "note     nothing is replayed: the run collects coverage") {
		t.Fatalf("want the reason in words:\n%s", out)
	}
}

func TestJestReplaysOnlyWhenAsked(t *testing.T) {
	env, _ := twoPlainTests(t)
	env.Environ = append(env.Environ, "VTC_RESULT_CACHE=")
	for range 2 {
		if out := jestShard(t, env, "by default", app.ExitOK); replays(t, out) != 0 {
			t.Fatalf("a file was replayed, and nobody asked for it:\n%s", out)
		}
	}
}
