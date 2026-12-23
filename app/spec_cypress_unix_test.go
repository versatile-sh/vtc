//go:build unix

package app_test

import (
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
	"github.com/versatile-sh/vtc/internal/split/spec"
)

const oddCypressSpec = "cypress/e2e/nested/it's $HOME;`touch pwned`.cy.js"

func cypressProject(t *testing.T) (string, app.Env) {
	t.Helper()
	if !strings.HasPrefix(t.Name(), "TestCypress") {
		t.Fatal("the gate e2e of vtc.yml runs the tests whose names start with TestCypress, so this one would never run")
	}
	if testing.Short() || os.Getenv("VTC_CYPRESS_E2E") != "1" {
		t.Skip("VTC_CYPRESS_E2E is not 1: skipping the Cypress runs")
	}
	from, err := filepath.Abs(filepath.Join("..", "internal", "split", "spec", "testdata", "project"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range []string{"cypress", "broken", "once"} {
		if err := os.CopyFS(filepath.Join(dir, name), os.DirFS(filepath.Join(from, name))); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"package.json", "cypress.config.js", "vtc.yml"} {
		data, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	odd := filepath.Join(dir, oddCypressSpec)
	if err := os.MkdirAll(filepath.Dir(odd), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(odd, []byte("it('runs from a path a shell would read', () => {})\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(from, "node_modules"), filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	return dir, newEnv(t, dir)
}

func cypressShards(t *testing.T, env app.Env, task, count string, dirs ...string) (all []spec.SpecResult, check result) {
	t.Helper()
	if r := cli(t, env, "spec", "plan", task, "--shards", count); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	for i, dir := range dirs {
		r := cli(t, env, "spec", "test", "--shard", string(rune('0'+i)))
		t.Logf("shard %d: exit %d\n%s%s", i, r.code, r.stdout, r.stderr)
		data, err := os.ReadFile(filepath.Join(env.Dir, dir, "results.json"))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("results of shard %d:\n%s", i, data)
		got, err := spec.ReadResults(data)
		if err != nil {
			t.Fatal(err)
		}
		if got.RunnerVersion == "" || got.Browser == nil || got.Browser.Version == "" || got.Pattern == nil {
			t.Errorf("shard %d does not name its Cypress, its browser and its specPattern: %+v", i, got)
		}
		for _, s := range got.Specs {
			for _, shot := range s.Screenshots {
				if _, err := os.Stat(filepath.Join(env.Dir, dir, filepath.FromSlash(shot.Path))); err != nil {
					t.Errorf("%s: %v", s.Path, err)
				}
			}
			if s.Video != "" {
				if _, err := os.Stat(filepath.Join(env.Dir, dir, filepath.FromSlash(s.Video))); err != nil {
					t.Errorf("%s: %v", s.Path, err)
				}
			}
		}
		all = append(all, got.Specs...)
	}
	return all, cli(t, env, append([]string{"spec", "check", ".vtc/spec-plan.json"}, dirs...)...)
}

func bySpec(t *testing.T, all []spec.SpecResult, path string) spec.SpecResult {
	t.Helper()
	i := slices.IndexFunc(all, func(s spec.SpecResult) bool { return s.Path == path })
	if i < 0 {
		t.Fatalf("no result of %s", path)
	}
	return all[i]
}

func TestCypressEndToEnd(t *testing.T) {
	dir, env := cypressProject(t)
	all, check := cypressShards(t, env, "e2e", "2", ".vtc/spec/0", ".vtc/spec/1")
	if check.code != app.ExitOK || !strings.Contains(check.stdout, "every one of the 3 specs ran exactly once") || !strings.Contains(check.stdout, "4 passed, 0 failed, 1 skipped, 1 flaky") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if s := bySpec(t, all, "cypress/e2e/retry.cy.js"); !slices.Equal(s.Tests[0].Attempts, []string{"failed", "passed"}) || !s.Tests[0].Flaky() || s.Video == "" || s.StartedAt == nil || s.EndedAt == nil || s.MS == nil {
		t.Errorf("a pass on the second attempt: %+v", s)
	}
	if s := bySpec(t, all, "cypress/e2e/pass.cy.js"); len(s.Tests) != 3 || s.Tests[2].Name != "sums › of big numbers › adds" || len(s.Screenshots) != 1 || s.Screenshots[0].Width == 0 {
		t.Errorf("titles and screenshots: %+v", s)
	}
	bySpec(t, all, oddCypressSpec)
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("the name of a spec ran as a command")
	}
	for i := range 2 {
		lines, short := progressOf(t, filepath.Join(dir, ".vtc", "spec", strconv.Itoa(i)))
		if len(lines) != 2**lines[0].Specs+2 || short[len(short)-1] != "end passed" {
			t.Fatalf("shard %d: want a start and an end of each spec, got\n%s", i, strings.Join(short, "\n"))
		}
		for at := 1; at < len(lines)-1; at += 2 {
			began, ended := lines[at], lines[at+1]
			if began.Status != "running" || ended.Status != "passed" || began.Spec != ended.Spec || ended.At.Before(*bySpec(t, all, began.Spec).EndedAt) || !began.At.Before(ended.At) || len(ended.Tests) == 0 {
				t.Errorf("shard %d: got %+v then %+v", i, began, ended)
			}
		}
	}
}

const watchingSetup = `(on, config) => {
      const note = (line) => fs.appendFileSync('handled', line + '\n')
      note('setup ' + config.configFile)
      on('before:run', ({ config }) => note('before run ' + config.configFile))
      on('before:spec', (spec) => note('before ' + spec.relative))
      on('task', { note: (line) => note(line) || null })
      on('after:spec', (spec, results) => note('after ' + spec.relative + ' ' + results.stats.passes))
      on('after:run', (results) => note('after run ' + results.totalPassed + ' ' + results.config.configFile))
      return RETURNED
    }`

func TestCypressShowsAProjectTheSameWithAndWithoutVtc(t *testing.T) {
	const path, changed, whole = "cypress/e2e/wide.cy.js", "{ viewportWidth: 321 }", "{ ...config, viewportWidth: 321 }"
	common, module := "const fs = require('fs')\nmodule.exports = CONFIG\n", "import fs from 'node:fs'\nexport default CONFIG\n"
	typed := "import fs from 'node:fs'\nimport { defineConfig } from 'cypress'\nconst own: string[] = []\nexport default defineConfig(CONFIG)\n"
	for name, c := range map[string]struct{ file, body, returned, manifest string }{
		"CommonJS":               {"cypress.config.cjs", common, changed, `{"type":"module"}`},
		"a module":               {"cypress.config.mjs", module, whole, `{}`},
		"a module in a folder":   {"ci/own.config.js", module, changed, `{"type":"module"}`},
		"TypeScript":             {"cypress.config.ts", typed, whole, `{}`},
		"TypeScript in a module": {"cypress.config.ts", typed, changed, `{"type":"module"}`},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := cypressProject(t)
			for _, old := range []string{"cypress.config.js", "cypress"} {
				if err := os.RemoveAll(filepath.Join(dir, old)); err != nil {
					t.Fatal(err)
				}
			}
			command, args := []string{"npx", "cypress", "run"}, []string{}
			if filepath.Dir(c.file) != "." {
				args = []string{"--config-file", c.file}
			}
			command = append(command, args...)
			config := "{ video: false, e2e: { supportFile: false, setupNodeEvents: " + strings.ReplaceAll(watchingSetup, "RETURNED", c.returned) + " } }"
			for file, text := range map[string]string{c.file: strings.ReplaceAll(c.body, "CONFIG", config), "package.json": c.manifest,
				path:      "it('sees the configuration of the project', () => {\n  expect(Cypress.config('viewportWidth')).to.equal(321)\n  cy.task('note', 'test ' + Cypress.config('configFile'))\n})\n",
				"vtc.yml": fmt.Sprintf("version: 1\ngates:\n  check:\n    steps:\n      - {id: e2e, run: %q, split: {by: cypress, shards: 1, args: [%s]}}\n", strings.Join(command, " "), strings.Join(args, ", "))} {
				if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(file)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			seen := func() string {
				handled := filepath.Join(dir, filepath.Dir(c.file), "handled")
				told, err := os.ReadFile(handled)
				if err != nil || os.Remove(handled) != nil {
					t.Fatalf("the project wrote nothing to %s: %v", handled, err)
				}
				return string(told)
			}
			plain := exec.CommandContext(t.Context(), command[0], command[1:]...)
			plain.Dir = dir
			if out, err := plain.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", strings.Join(command, " "), err, out)
			}
			want := seen()
			_, check := cypressShards(t, env, "e2e", "1", ".vtc/spec/0")
			if check.code != app.ExitOK || !strings.Contains(check.stdout, "1 passed, 0 failed") {
				t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
			}
			first, _, _ := strings.Cut(want, "\n")
			own := strings.TrimPrefix(first, "setup ")
			inATest := map[string]string{changed: filepath.Base(c.file), whole: own}[c.returned]
			if got := seen(); got != want || !strings.HasSuffix(own, "/"+c.file) || !strings.Contains(want, "\ntest "+inATest+"\n") {
				t.Errorf("the project saw under vtc\n%s\nand under %s\n%s", got, strings.Join(command, " "), want)
			}
			if _, short := progressOf(t, filepath.Join(dir, ".vtc", "spec", "0")); !slices.Equal(short, []string{"start", "spec running " + path, "spec passed " + path, "end passed"}) {
				t.Errorf("got %q", short)
			}
		})
	}
}

func TestCypressRunByVtcAgreesWithTheUnsplitRun(t *testing.T) {
	dir, env := cypressProject(t)
	commitAll(t, dir, ".vtc/\nnode_modules\n")
	for _, args := range [][]string{{"run", "e2e", "--serial", "--label", "reference"}, {"run", "e2e", "--concurrency", "2"}, {"compare"}} {
		if r := cli(t, env, args...); r.code != app.ExitOK {
			t.Fatalf("%v: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
		}
	}
}

func TestCypressFailuresAreNamed(t *testing.T) {
	_, env := cypressProject(t)
	all, check := cypressShards(t, env, "broken", "2", ".vtc/spec/0", ".vtc/spec/1")
	if check.code != app.ExitFail || strings.Contains(check.stdout, "no record") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if s := bySpec(t, all, "broken/fail.cy.js"); !slices.Equal(s.Tests[0].Attempts, []string{"failed", "failed"}) || !strings.Contains(s.Tests[0].Message, "to equal 'right'") || s.Tests[1].Result != spec.Pass || len(s.Screenshots) == 0 {
		t.Errorf("a failed test: %+v", s)
	}
	for _, path := range []string{"broken/compile.cy.js", "broken/hook.cy.js"} {
		if s := bySpec(t, all, path); !s.Failed() {
			t.Errorf("%s must fail: %+v", path, s)
		}
	}
	if s := bySpec(t, all, "broken/empty.cy.js"); len(s.Tests) != 0 {
		t.Errorf("a spec with no tests: %+v", s)
	}
	if r := cli(t, env, "spec", "times", "merge", ".vtc/spec/0", ".vtc/spec/1"); r.code != app.ExitOK {
		t.Fatalf("times: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	again, _ := cypressShards(t, env, "broken", "1", ".vtc/spec/0")
	if order := inStartOrder(t, again); !slices.Equal(order, []string{"broken/compile.cy.js", "broken/fail.cy.js", "broken/hook.cy.js", "broken/empty.cy.js"}) {
		t.Errorf("Cypress must run the specs that failed last time first, got %v", order)
	}
}

func TestCypressStartsNoOtherSpecAfterAFailedOne(t *testing.T) {
	dir, env := cypressProject(t)
	if r := cli(t, env, "spec", "plan", "broken", "--shards", "1"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	r := cli(t, env, "spec", "test", "--shard", "0", "--max-failures", "1")
	t.Logf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	record := filepath.Join(dir, ".vtc", "spec", "0")
	got := shardResults(t, record)
	if r.code != app.ExitFail || len(got.Problems) != 0 || !slices.Equal(got.Paths(), []string{"broken/compile.cy.js"}) || got.NotRun == nil || !slices.Equal(got.NotRun.Specs, []string{"broken/empty.cy.js", "broken/fail.cy.js", "broken/hook.cy.js"}) {
		t.Errorf("got %+v", got)
	}
	if s := bySpec(t, got.Specs, "broken/compile.cy.js"); !s.Failed() || got.RunnerVersion == "" || got.Browser == nil || got.Browser.Version == "" || got.Pattern == nil {
		t.Errorf("what ran must be told as in a whole run: %+v", got)
	}
	log, err := os.ReadFile(filepath.Join(record, "log.txt"))
	if err != nil || !strings.Contains(string(log), "vtc starts no other spec: 1 failed, as many as max-failures allows") {
		t.Errorf("the log must say why Cypress stopped: %v\n%s", err, log)
	}
	if _, told := progressOf(t, record); !slices.Equal(told, []string{"start", "spec running broken/compile.cy.js", "spec failed broken/compile.cy.js", "spec not_run broken/empty.cy.js", "spec not_run broken/fail.cy.js", "spec not_run broken/hook.cy.js", "end failed"}) {
		t.Errorf("got %q", told)
	}
	if check := cli(t, env, "spec", "check", ".vtc/spec-plan.json", ".vtc/spec/0"); check.code != app.ExitFail || !strings.Contains(check.stdout, "shard 0 stopped after 1 failed spec, as max-failures says, and did not run 3 specs (broken/empty.cy.js, ") || strings.Contains(check.stdout, "missing") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}

func TestCypressKeepsTheSpecsThatEndedWhenItIsCancelled(t *testing.T) {
	const slow = "cypress/e2e/zz-slow.cy.js"
	dir, env := cypressProject(t)
	if err := os.WriteFile(filepath.Join(dir, slow), []byte("it('is still running', () => { cy.wait(120000) })\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := cli(t, env, "spec", "plan", "e2e", "--shards", "1"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	s := stoppable{rerun: rerun{t: t, dir: dir, env: env}}
	cmd, out := s.start(os.Args[0], "spec", "test", "--shard", "0")
	record := filepath.Join(dir, ".vtc", "spec", "0")
	for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if told, _ := os.ReadFile(filepath.Join(record, "progress.ndjson")); strings.Contains(string(told), `"spec":"`+slow+`","status":"running"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not start", slow)
		}
	}
	began := time.Now()
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	took := time.Since(began)
	t.Logf("exit %d after %s\n%s", cmd.ProcessState.ExitCode(), took, out)
	got, rec := s.left()
	if took > wellUnderGitHubsLimit || cmd.ProcessState.ExitCode() != app.ExitFail || rec.ExitCode != app.ExitFail || len(got.Problems) != 0 || got.RunnerVersion == "" || got.Browser == nil || got.Pattern == nil ||
		got.NotRun == nil || got.NotRun.Reason != "was cancelled" || !slices.Equal(got.NotRun.Specs, []string{slow}) || len(got.Specs) != 3 {
		t.Fatalf("want 3 specs that ended and %s as not run, soon: %+v, %+v", slow, rec, got)
	}
	for _, one := range got.Specs {
		if _, err := os.Stat(filepath.Join(record, filepath.FromSlash(one.Video))); err != nil || one.Video == "" || one.Failed() || one.MS == nil || one.EndedAt == nil {
			t.Errorf("a spec that ended keeps its video and its times: %+v, %v", one, err)
		}
	}
	if _, told := progressOf(t, record); len(told) != 2+3*2+2 || told[len(told)-2] != "spec not_run "+slow || told[len(told)-1] != "end failed" {
		t.Errorf("got %q", told)
	}
	if check := cli(t, env, "spec", "check", ".vtc/spec-plan.json", ".vtc/spec/0"); check.code != app.ExitFail || !strings.Contains(check.stdout, "FAIL     shard 0 was cancelled, and did not run 1 spec ("+slow+")") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}

func TestCypressRunsAgainOnlyWhatDidNotPass(t *testing.T) {
	const failed, passed = "once/once.cy.js", "once/steady.cy.js"
	dir, env := cypressProject(t)
	commitAll(t, dir, ".vtc/\nnode_modules\n")
	r := cli(t, env, "spec", "plan", "once", "--shards", "2", "--json")
	plan, err := spec.ParsePlan([]byte(r.stdout))
	if err != nil {
		t.Fatalf("%v\n%s%s", err, r.stdout, r.stderr)
	}
	again := slices.IndexFunc(plan.Shards, func(s spec.PlannedShard) bool { return slices.Contains(s.Specs, failed) })
	if !slices.Contains(plan.Shards[again].Specs, passed) {
		t.Fatalf("the shard that runs again must hold a spec that passed: %+v", plan.Shards)
	}
	attempt := func(n string, shard, want int) result {
		t.Helper()
		r := cli(t, withEnv(env, "GITHUB_RUN_ATTEMPT="+n), "spec", "test", "--shard", strconv.Itoa(shard), "--earlier", ".vtc/earlier")
		t.Logf("attempt %s of shard %d: exit %d\n%s%s", n, shard, r.code, r.stdout, r.stderr)
		if r.code != want {
			t.Fatalf("attempt %s of shard %d: want exit %d, got %d", n, shard, want, r.code)
		}
		return r
	}
	attempt("1", 1-again, app.ExitOK)
	attempt("1", again, app.ExitFail)
	record := filepath.Join(dir, ".vtc", "spec", strconv.Itoa(again))
	if err := os.Rename(record, filepath.Join(dir, ".vtc", "earlier")); err != nil {
		t.Fatal(err)
	}
	if r := attempt("2", again, app.ExitOK); !strings.Contains(r.stdout, "earlier  1 of 2 specs passed in an earlier attempt and will not run again\n") {
		t.Errorf("got\n%s", r.stdout)
	}
	got := shardResults(t, record)
	was, now := bySpec(t, got.Specs, passed), bySpec(t, got.Specs, failed)
	if was.FromAttempt != 1 || !strings.HasPrefix(was.Video, "results-files/attempt-1/") || len(was.Screenshots) != 1 || now.FromAttempt != 0 || now.Failed() || now.Video == "" || got.Browser == nil || len(got.Problems) != 0 {
		t.Fatalf("got %+v", got)
	}
	for _, name := range []string{was.Video, was.Screenshots[0].Path, now.Video} {
		if _, err := os.Stat(filepath.Join(record, filepath.FromSlash(name))); err != nil {
			t.Error(err)
		}
	}
	if _, told := progressOf(t, record); !slices.Equal(told, []string{"start", "spec passed " + passed, "spec running " + failed, "spec passed " + failed, "end passed"}) {
		t.Errorf("Cypress must run the spec that failed and no other, got %q", told)
	}
	check := cli(t, env, "spec", "check", ".vtc/spec-plan.json", ".vtc/spec/0", ".vtc/spec/1")
	if check.code != app.ExitOK || !strings.Contains(check.stdout, "every one of the 3 specs ran exactly once") || !strings.Contains(check.stdout, "1 spec passed in an earlier attempt at its shard and did not run again") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}

func inStartOrder(t *testing.T, all []spec.SpecResult) []string {
	t.Helper()
	for _, s := range all {
		if s.StartedAt == nil {
			t.Fatalf("Cypress did not tell when it started %s", s.Path)
		}
	}
	return spec.Results{Specs: slices.SortedFunc(slices.Values(all), func(a, b spec.SpecResult) int { return a.StartedAt.Compare(*b.StartedAt) })}.Paths()
}

func TestCypressSpecsThatFilesMissesFailTheShard(t *testing.T) {
	_, env := cypressProject(t)
	_, check := cypressShards(t, env, "narrow", "1", ".vtc/spec/0")
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "the specPattern of Cypress selects "+oddCypressSpec+", and no glob of files does") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}
