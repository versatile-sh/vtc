package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const project = `version: 1
gates:
  check:
    steps:
      - id: build
        run: mkdir -p out && echo built > out/build.txt
      - id: unit
        run: ["test -f out/build.txt", "echo unit ok"]
        needs: [build]
        locks: [cache]
      - id: lint
        run: test -z "$INJECT_FAIL"
        locks: [cache]
      - id: docs
        run: test "$(basename "$PWD")" = sub && echo "$DOCS_MODE"
        dir: sub
        env: { DOCS_MODE: strict }
`

type result struct {
	code   int
	stdout string
	stderr string
}

func newEnv(t *testing.T, dir string, extra ...string) app.Env {
	t.Helper()
	environ := append(append(os.Environ(), "VTC_VXTEST=off", "GITHUB_EVENT_NAME=", "GITHUB_REF=", "CI_PIPELINE_SOURCE=", "CI_COMMIT_BRANCH=", "CI_DEFAULT_BRANCH="), extra...)
	return app.Env{Now: time.Now, Dir: dir, Environ: environ, CPUs: 4, Registry: app.DefaultRegistry(environ), Temp: t.TempDir(), Cache: t.TempDir()}
}

const hungAfter = 5 * time.Minute

func alarm(t *testing.T, during ...string) *time.Timer {
	t.Helper()
	name := t.Name()
	return time.AfterFunc(hungAfter, func() {
		debug.SetTraceback("all")
		panic(fmt.Sprintf("%s: %q still runs after %s", name, during, hungAfter))
	})
}

func cli(t *testing.T, env app.Env, args ...string) result {
	t.Helper()
	defer alarm(t, args...).Stop()
	var out, errOut bytes.Buffer
	code := app.Run(t.Context(), env, args, &out, &errOut)
	return result{code: code, stdout: out.String(), stderr: errOut.String()}
}

func setup(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vtc.yml"), []byte(project), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

type runJSON struct {
	Dir string `json:"dir"`
	schema.Report
}

func runReport(t *testing.T, r result) runJSON {
	t.Helper()
	var rep runJSON
	if err := json.Unmarshal([]byte(r.stdout), &rep); err != nil {
		t.Fatalf("run --json output: %v\n%s\n%s", err, r.stdout, r.stderr)
	}
	return rep
}

func TestSerialAndParallelRunsCompareSame(t *testing.T) {
	dir := setup(t)
	commitAll(t, dir, "out/\n")
	env := newEnv(t, dir)
	serial := cli(t, env, "run", "--serial", "--label", "Reference Run", "--json")
	if serial.code != app.ExitOK {
		t.Fatalf("serial: %d\n%s%s", serial.code, serial.stdout, serial.stderr)
	}
	ref := runReport(t, serial)
	if !strings.HasSuffix(ref.Name, "-serial-reference-run") || ref.Mode != schema.ModeSerial || ref.Jobs != 1 {
		t.Fatalf("serial report %+v", ref.Report)
	}
	parallel := cli(t, env, "run", "--gate", "check", "--jobs", "3", "--json")
	if parallel.code != app.ExitOK {
		t.Fatalf("parallel: %d\n%s%s", parallel.code, parallel.stdout, parallel.stderr)
	}
	par := runReport(t, parallel)
	if par.Mode != schema.ModeParallel || par.Jobs != 3 || par.Schema != schema.Version || par.Version != app.Version || par.HostCPUs != 4 {
		t.Fatalf("parallel report %+v", par.Report)
	}
	for _, s := range par.Steps {
		if s.Status != schema.StatusPassed || s.ExitCode != 0 || s.Log != "steps/"+s.ID+".log" {
			t.Errorf("step %+v", s)
		}
		if _, err := os.Stat(filepath.Join(par.Dir, s.Log)); err != nil {
			t.Errorf("log of %s: %v", s.ID, err)
		}
	}
	if !strings.Contains(parallel.stderr, "ok       docs") || !strings.Contains(parallel.stderr, "start    build") {
		t.Errorf("live lines:\n%s", parallel.stderr)
	}
	docsLog, err := os.ReadFile(filepath.Join(par.Dir, "steps", "docs.log"))
	if err != nil || !strings.Contains(string(docsLog), "strict") {
		t.Errorf("docs log %q %v", docsLog, err)
	}
	cmp := cli(t, env, "compare", ref.Name, par.Name)
	if cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "SAME: 4 steps agree") {
		t.Fatalf("compare: %d\n%s%s", cmp.code, cmp.stdout, cmp.stderr)
	}
}

func TestInjectedFailureComparesDiff(t *testing.T) {
	dir := setup(t)
	commitAll(t, dir, "out/\n")
	ref := cli(t, newEnv(t, dir), "run", "--serial", "--json")
	if ref.code != app.ExitOK {
		t.Fatalf("reference: %s%s", ref.stdout, ref.stderr)
	}
	broken := cli(t, newEnv(t, dir, "INJECT_FAIL=1"), "run", "--json")
	if broken.code != app.ExitFail {
		t.Fatalf("broken run exit %d", broken.code)
	}
	rep := runReport(t, broken)
	if rep.Status != schema.StatusFailed {
		t.Fatalf("status %s", rep.Status)
	}
	cmp := cli(t, newEnv(t, dir), "compare", runReport(t, ref).Name, rep.Name)
	if cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "DIFF  lint: status passed vs failed") || !strings.Contains(cmp.stdout, "DIFF: 1 of 4 steps differ") {
		t.Fatalf("compare: %d\n%s", cmp.code, cmp.stdout)
	}
	report := cli(t, newEnv(t, dir), "report")
	if report.code != app.ExitOK || !strings.Contains(report.stdout, "FAILED lint") || !strings.Contains(report.stdout, "| $ test -z \"$INJECT_FAIL\"") || !strings.Contains(report.stdout, "sum of step walls") {
		t.Fatalf("report:\n%s%s", report.stdout, report.stderr)
	}
}

func TestFailedNeedIsSkippedAndExitIsOne(t *testing.T) {
	dir := t.TempDir()
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: exit 4\n      - id: b\n        run: echo b\n        needs: [a]\n"
	if err := os.WriteFile(filepath.Join(dir, "vtc.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, newEnv(t, dir), "run")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "FAIL     a") || !strings.Contains(r.stdout, "skipped  b  needs a, which failed") {
		t.Fatalf("%d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestPlanPrintsWaves(t *testing.T) {
	dir := setup(t)
	r := cli(t, newEnv(t, dir), "plan", "--json")
	var p struct {
		Gate  string `json:"gate"`
		Waves [][]struct {
			ID string `json:"id"`
		} `json:"waves"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &p); err != nil {
		t.Fatal(err)
	}
	if p.Gate != "check" || len(p.Waves) != 2 || len(p.Waves[0]) != 3 || p.Waves[1][0].ID != "unit" {
		t.Fatalf("plan %+v", p)
	}
	text := cli(t, newEnv(t, dir), "plan")
	if !strings.Contains(text.stdout, "check: 4 steps in 2 waves") || !strings.Contains(text.stdout, "needs build  locks cache") {
		t.Fatalf("plan:\n%s", text.stdout)
	}
}

func TestConfigErrorsExitTwoNamingTheFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vtc.yml"), []byte("version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        needz: [b]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, newEnv(t, dir), "run")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, "vtc.yml: line 7: unknown key \"needz\"") {
		t.Fatalf("%d\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, ".vtc")); !os.IsNotExist(err) {
		t.Fatal("a run folder was created for an invalid file")
	}
	for _, args := range [][]string{{"nope"}, {"compare", "one"}, {"run", "--jobs", "0"}} {
		if r := cli(t, newEnv(t, dir), args...); r.code != app.ExitUsage {
			t.Errorf("%v: exit %d", args, r.code)
		}
	}
	if r := cli(t, newEnv(t, dir)); r.code != app.ExitOK || !strings.Contains(r.stdout, "usage:") {
		t.Errorf("no arguments: %d %s", r.code, r.stdout)
	}
}

type fakeSource struct{}

func (fakeSource) Gate(_ context.Context, _, arg string, _ port.SourceOptions) (port.Gate, error) {
	return port.Gate{Name: arg, Steps: []port.Step{{ID: "one", Run: []string{"echo one"}}, {ID: "two", Run: []string{"echo two"}, Needs: []string{"one"}}}}, nil
}

func TestInitWritesFromASourceAndIgnoresRuns(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	env := newEnv(t, dir)
	env.Registry.Sources["fake"] = fakeSource{}
	r := cli(t, env, "init", "--from", "fake:ci")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "gate ci, 2 steps from fake:ci") || !strings.Contains(r.stdout, "chained in file order, as mise runs them: one -> two") {
		t.Fatalf("%d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("init must not create or edit the project's .gitignore: %v", err)
	}
	ignore, err := os.ReadFile(filepath.Join(dir, ".vtc", ".gitignore"))
	if err != nil || string(ignore) != "*\n" {
		t.Fatalf(".vtc/.gitignore %q %v", ignore, err)
	}
	if again := cli(t, env, "init"); again.code != app.ExitUsage || !strings.Contains(again.stderr, "--force") {
		t.Fatalf("overwrite without --force: %d %s", again.code, again.stderr)
	}
	forced := cli(t, env, "init", "--force")
	if forced.code != app.ExitOK || !strings.Contains(forced.stdout, "starter") {
		t.Fatalf("--force: %d %s", forced.code, forced.stdout)
	}
	if run := cli(t, env, "run"); run.code != app.ExitOK {
		t.Fatalf("starter run: %d %s%s", run.code, run.stdout, run.stderr)
	}
	if bad := cli(t, env, "init", "--force", "--from", "nosuch:x"); bad.code != app.ExitUsage || !strings.Contains(bad.stderr, "known: fake, mise") {
		t.Fatalf("unknown source: %d %s", bad.code, bad.stderr)
	}
}

func TestReportsAreKeptPerRun(t *testing.T) {
	dir := setup(t)
	env := newEnv(t, dir)
	for range 2 {
		if r := cli(t, env, "run", "--serial", "--label", "same"); r.code != app.ExitOK {
			t.Fatalf("%s%s", r.stdout, r.stderr)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, ".vtc", "runs"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("runs %v %v", entries, err)
	}
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(dir, ".vtc", "runs", e.Name(), "report.json")); err != nil {
			t.Errorf("%s: %v", e.Name(), err)
		}
	}
}

func TestOnlyRunsTheNamedStepsAndTheirNeeds(t *testing.T) {
	dir := setup(t)
	r := cli(t, newEnv(t, dir), "run", "unit", "--json")
	rep := runReport(t, r)
	if r.code != app.ExitOK || len(rep.Steps) != 2 || rep.Steps[0].ID != "build" || rep.Steps[1].ID != "unit" {
		t.Fatalf("%d %+v", r.code, rep.Steps)
	}
}

func TestNewEnvIgnoresTheCIEventOfTheRunner(t *testing.T) {
	t.Setenv("GITHUB_EVENT_NAME", "schedule")
	t.Setenv("CI_PIPELINE_SOURCE", "schedule")
	env := newEnv(t, t.TempDir())
	last := map[string]string{}
	for _, kv := range env.Environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			last[k] = v
		}
	}
	for _, k := range []string{"GITHUB_EVENT_NAME", "GITHUB_REF", "CI_PIPELINE_SOURCE", "CI_COMMIT_BRANCH", "CI_DEFAULT_BRANCH"} {
		if last[k] != "" {
			t.Errorf("%s = %q reaches the tests", k, last[k])
		}
	}
}
