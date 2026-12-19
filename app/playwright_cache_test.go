//go:build !windows

package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

func cachedPlaywrightEnv(t *testing.T, log string) app.Env {
	t.Helper()
	env := playwrightEnv(t, "FAKE_NPX_LOG="+log)
	raw, err := os.ReadFile(filepath.Join("..", "internal", "split", "playwright", "testdata", "list-serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	config, _ := doc["config"].(map[string]any)
	config["rootDir"] = env.Dir
	config["configFile"] = filepath.Join(env.Dir, "playwright.config.ts")
	projects, _ := config["projects"].([]any)
	for _, p := range projects {
		if m, ok := p.(map[string]any); ok {
			m["testDir"] = env.Dir
		}
	}
	list := filepath.Join(t.TempDir(), "list.json")
	rooted, _ := json.Marshal(doc)
	if err := os.WriteFile(list, rooted, 0o644); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"a.spec.ts":            "import { h } from './helper'\ntest('a', h)\n",
		"helper.ts":            "export const h = 1\n",
		"b.spec.ts":            "test('b')\n",
		"serial.spec.ts":       "test('serial')\n",
		"playwright.config.ts": "export default {}\n",
		"package-lock.json":    `{"lockfileVersion":3}`,
		filepath.Join("node_modules", "playwright-core", "browsers.json"): `{"browsers":[{"name":"chromium","revision":"1200","browserVersion":"143.0.0.0"}]}`,
	}
	for name, body := range files {
		path := filepath.Join(env.Dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\necho v24.0.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := ""
	for _, kv := range env.Environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	env.Environ = append(slices.Clone(env.Environ), "FAKE_LIST="+list, "PATH="+bin+string(os.PathListSeparator)+path)
	env.Registry = app.DefaultRegistry(env.Environ)
	return env
}

func timedPlaywrightPlan(t *testing.T, env app.Env) {
	t.Helper()
	if r := cli(t, env, "playwright", "plan", "e2e", "--shards", "2"); r.code != app.ExitOK {
		t.Fatalf("first plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	for i := range 2 {
		if r := cli(t, env, "playwright", "test", "--shard", strconv.Itoa(i)); r.code != app.ExitOK {
			t.Fatalf("timing shard %d: %d\n%s%s", i, r.code, r.stdout, r.stderr)
		}
	}
	merged := filepath.Join(env.Dir, ".vtc", "playwright-times.json")
	if r := cli(t, env, append([]string{"playwright", "times", "merge", "--out", merged}, shardDirs(env, 2)...)...); r.code != app.ExitOK {
		t.Fatalf("merge: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, env, "playwright", "plan", "e2e", "--shards", "1"); r.code != app.ExitOK || !strings.Contains(r.stdout, "by test-list") {
		t.Fatalf("timed plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func testRuns(t *testing.T, log string) int {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(line, "--test-list") {
			n++
		}
	}
	return n
}

func checkOnce(t *testing.T, env app.Env, what string) {
	t.Helper()
	planFile := filepath.Join(env.Dir, ".vtc", "playwright-plan.json")
	if r := cli(t, env, append([]string{"playwright", "check", planFile}, shardDirs(env, 1)...)...); r.code != app.ExitOK || !strings.Contains(r.stdout, "ok       every one of the 20 tests ran exactly once") {
		t.Fatalf("check %s: %d\n%s%s", what, r.code, r.stdout, r.stderr)
	}
}

func TestPlaywrightShardReplaysUnchangedFilesAndRunsOnlyTheEditedOne(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := cachedPlaywrightEnv(t, log)
	timedPlaywrightPlan(t, env)
	first := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if first.code != app.ExitOK || !strings.Contains(first.stdout, "cache    0 files replayed, 3 files stored") {
		t.Fatalf("storing run: %d\n%s%s", first.code, first.stdout, first.stderr)
	}
	checkOnce(t, env, "after storing")
	runs := testRuns(t, log)
	replay := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if replay.code != app.ExitOK || !strings.Contains(replay.stdout, "cache    3 files replayed, 0 files stored") || testRuns(t, log) != runs {
		t.Fatalf("all replayed, want no Playwright run: %d\n%s%s", replay.code, replay.stdout, replay.stderr)
	}
	checkOnce(t, env, "after a full replay")
	if err := os.WriteFile(filepath.Join(env.Dir, "a.spec.ts"), []byte("import { h } from './helper'\ntest('a', h + 1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mixed := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if mixed.code != app.ExitOK || !strings.Contains(mixed.stdout, "cache    2 files replayed, 1 file stored") || testRuns(t, log) != runs+1 {
		t.Fatalf("one spec changed: %d\n%s%s", mixed.code, mixed.stdout, mixed.stderr)
	}
	ran, err := os.ReadFile(filepath.Join(env.Dir, ".vtc", "playwright", "0", "list.txt"))
	if err != nil || !strings.Contains(string(ran), "a.spec.ts") || strings.Contains(string(ran), "b.spec.ts") {
		t.Fatalf("the run after a spec change listed %q, %v; want only a.spec.ts", ran, err)
	}
	checkOnce(t, env, "after a mixed run")
}

func TestPlaywrightShardCacheStaysOffWhenNoSpecHasACompleteImportGraph(t *testing.T) {
	env := cachedPlaywrightEnv(t, filepath.Join(t.TempDir(), "npx.log"))
	for _, f := range []string{"a.spec.ts", "b.spec.ts", "serial.spec.ts"} {
		if err := os.WriteFile(filepath.Join(env.Dir, f), []byte("const m = require(process.env.SPEC)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	timedPlaywrightPlan(t, env)
	r := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "cache    off: no test file of this shard has a complete import graph") {
		t.Fatalf("shard: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestPlaywrightShardKeysEveryVariableButTheVolatileOnes(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := cachedPlaywrightEnv(t, log)
	timedPlaywrightPlan(t, env)
	first := cli(t, withEnv(env, "FOO=1", "GITHUB_RUN_ID=1", "SHLVL=1"), "playwright", "test", "--shard", "0", "--cache")
	if first.code != app.ExitOK || !strings.Contains(first.stdout, "cache    0 files replayed, 3 files stored") {
		t.Fatalf("storing run: %d\n%s%s", first.code, first.stdout, first.stderr)
	}
	runs := testRuns(t, log)
	volatile := cli(t, withEnv(env, "FOO=1", "GITHUB_RUN_ID=2", "SHLVL=2"), "playwright", "test", "--shard", "0", "--cache")
	if volatile.code != app.ExitOK || !strings.Contains(volatile.stdout, "cache    3 files replayed, 0 files stored") || testRuns(t, log) != runs {
		t.Fatalf("only volatile variables changed, want every file replayed: %d\n%s%s", volatile.code, volatile.stdout, volatile.stderr)
	}
	changed := cli(t, withEnv(env, "FOO=2", "GITHUB_RUN_ID=2", "SHLVL=2"), "playwright", "test", "--shard", "0", "--cache")
	if changed.code != app.ExitOK || !strings.Contains(changed.stdout, "cache    0 files replayed, 3 files stored") || testRuns(t, log) != runs+1 {
		t.Fatalf("FOO, which a spec may read, changed: want every file run again: %d\n%s%s", changed.code, changed.stdout, changed.stderr)
	}
	checkOnce(t, env, "after a changed variable")
}

func TestPlaywrightShardRunsAgainWhenAnUnimportedServerScriptChanges(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := cachedPlaywrightEnv(t, log)
	mock := filepath.Join(env.Dir, "mock-server.ts")
	if err := os.WriteFile(mock, []byte("serve(1)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	timedPlaywrightPlan(t, env)
	first := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if first.code != app.ExitOK || !strings.Contains(first.stdout, "cache    0 files replayed, 3 files stored") {
		t.Fatalf("storing run: %d\n%s%s", first.code, first.stdout, first.stderr)
	}
	runs := testRuns(t, log)
	if err := os.WriteFile(mock, []byte("serve(2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "cache    0 files replayed, 3 files stored") || testRuns(t, log) != runs+1 {
		t.Fatalf("a server script no spec imports changed: want every file run again: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	checkOnce(t, env, "after a server script change")
}

func TestPlaywrightShardRunsAgainWhenAPackageOrAStoredLoginIsEditedInPlace(t *testing.T) {
	for _, name := range []string{"node_modules/lib/index.js", ".auth/user.json"} {
		t.Run(name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "npx.log")
			env := cachedPlaywrightEnv(t, log)
			file := filepath.Join(env.Dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			timedPlaywrightPlan(t, env)
			if r := cli(t, env, "playwright", "test", "--shard", "0", "--cache"); r.code != app.ExitOK || !strings.Contains(r.stdout, "3 files stored") {
				t.Fatalf("storing run: %d\n%s%s", r.code, r.stdout, r.stderr)
			}
			if err := os.WriteFile(file, []byte("2\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			r := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
			if r.code != app.ExitOK || !strings.Contains(r.stdout, "cache    0 files replayed, 3 files stored") {
				t.Fatalf("%s changed and a pass was replayed: %d\n%s%s", name, r.code, r.stdout, r.stderr)
			}
		})
	}
}

func TestPlaywrightShardRunsEveryFileWhenAHelperOfOneSpecChanges(t *testing.T) {
	env := cachedPlaywrightEnv(t, filepath.Join(t.TempDir(), "npx.log"))
	timedPlaywrightPlan(t, env)
	if r := cli(t, env, "playwright", "test", "--shard", "0", "--cache"); r.code != app.ExitOK || !strings.Contains(r.stdout, "3 files stored") {
		t.Fatalf("storing run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if err := os.WriteFile(filepath.Join(env.Dir, "helper.ts"), []byte("export const h = 22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "cache    0 files replayed, 3 files stored") {
		t.Fatalf("b.spec.ts may read the helper a.spec.ts imports, and its pass was replayed: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestPlaywrightShardStoresNothingOfARunThatDidNotPassWhole(t *testing.T) {
	for name, fault := range map[string]string{"an error beside the tests": "FAKE_ERROR=db not closed", "an exit no test explains": "FAKE_EXIT=3", "a failed test, which may hide another cause": "FAKE_FAIL=pays [card]"} {
		t.Run(name, func(t *testing.T) {
			env := cachedPlaywrightEnv(t, filepath.Join(t.TempDir(), "npx.log"))
			timedPlaywrightPlan(t, env)
			env = withEnv(env, fault)
			for _, run := range []string{"first", "second"} {
				r := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
				if r.code != app.ExitFail || !strings.Contains(r.stdout, "cache    0 files replayed, 0 files stored: ") {
					t.Fatalf("%s run: %d\n%s%s", run, r.code, r.stdout, r.stderr)
				}
			}
		})
	}
}

func TestPlaywrightShardStoresNothingWhenARunWritesNoReport(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := cachedPlaywrightEnv(t, log)
	timedPlaywrightPlan(t, env)
	flag := filepath.Join(t.TempDir(), "no-report")
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env = withEnv(env, "FAKE_NO_REPORT="+flag)
	lost := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if lost.code == app.ExitOK || strings.Contains(lost.stdout, "stored") {
		t.Fatalf("a run that wrote no report must fail and store nothing: %d\n%s%s", lost.code, lost.stdout, lost.stderr)
	}
	runs := testRuns(t, log)
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	again := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if again.code != app.ExitOK || !strings.Contains(again.stdout, "cache    0 files replayed, 3 files stored") || testRuns(t, log) != runs+1 {
		t.Fatalf("the next run must replay nothing and run every file: %d\n%s%s", again.code, again.stdout, again.stderr)
	}
	checkOnce(t, env, "after a run without a report")
}

func TestPlaywrightShardKeepsNoPassOfAFileThatChangedWhileItRan(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := cachedPlaywrightEnv(t, log)
	timedPlaywrightPlan(t, env)
	helper := filepath.Join(env.Dir, "helper.ts")
	broken := "export const h = 'broken'\n"
	if err := os.WriteFile(helper, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	mended := cli(t, withEnv(env, "FAKE_MENDS="+helper), "playwright", "test", "--shard", "0", "--cache")
	if mended.code != app.ExitOK || !strings.Contains(mended.stdout, "0 files stored") || !strings.Contains(mended.stdout, "changed while it ran") {
		t.Fatalf("a helper mended during the run: %d\n%s%s", mended.code, mended.stdout, mended.stderr)
	}
	if err := os.WriteFile(helper, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	again := cli(t, withEnv(env, "FAKE_FAIL=adds"), "playwright", "test", "--shard", "0", "--cache")
	if again.code == app.ExitOK {
		t.Fatalf("the broken helper is back and its pass is replayed:\n%s%s", again.stdout, again.stderr)
	}
}
