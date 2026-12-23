//go:build unix

package app_test

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/internal/timing"
	"github.com/versatile-sh/vtc/port"
)

const slowRunner = `for f in "$@"; do
  [ "$f" = "$SLOW" ] || continue
  [ -n "$DEAF" ] && trap 'echo heard >> .vtc/heard' INT
  echo "$f" > .vtc/started
  while [ ! -e .vtc/go ]; do sleep 0.02; done
done
` + specRunner

const cypressYML = `version: 1
gates:
  check:
    steps:
      - id: api
        run: npx cypress run
        split: {by: cypress, shards: 1, files: ["tests/s*.spec"]}
`

const slowCypress = `const { spawnSync } = require('child_process')
process.on('SIGINT', () => {})
exports.cli = { parseRunArguments: async () => ({}) }
exports.run = async ({ spec, configFile }) => {
  const report = '.vtc/told-' + process.pid + '.json'
  const child = spawnSync(process.execPath, [require.resolve('./child.js'), report, configFile, ...spec.split(',')], { stdio: 'inherit' })
  if (child.status !== 0) return { status: 'failed', message: 'the browser was closed' }
  return JSON.parse(require('fs').readFileSync(report, 'utf8'))
}
`

const slowCypressChild = `const fs = require('fs')
const path = require('path')
const project = process.cwd()
const [report, configFile, ...given] = process.argv.slice(2)
const { SLOW = '', SEEN, MEETS, DIES, FAILS, NOISE = 0 } = process.env
const handlers = {}
const config = { specPattern: ['tests/s*.spec'], excludeSpecPattern: [] }
const told = { cypressVersion: '16.6.0', browserName: 'electron', browserVersion: '150', config, totalFailed: 0, runs: [] }
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const hang = async (name) => {
  fs.writeFileSync(path.join(project, '.vtc', 'started'), name)
  await wait(60000)
}
const meet = async () => {
  const { XVFB_DISPLAY_NUM: display, XDG_CONFIG_HOME: home, CYPRESS_VIDEOS_FOLDER: videos, VTC_SPEC_PROGRESS: progress } = process.env
  fs.mkdirSync(SEEN, { recursive: true })
  fs.writeFileSync(path.join(SEEN, String(process.pid)), JSON.stringify({ specs: given, display, home, videos, progress }))
  for (let i = 0; fs.readdirSync(SEEN).length < Number(MEETS); i++) {
    if (i > 5000) throw new Error('no other shard runs at the same time')
    await wait(5)
  }
}
let running
process.on('SIGINT', () => {
  handlers['after:spec'](running, { error: 'the browser just crashed', stats: { failures: 1 } })
  process.exit(1)
})
const main = async () => {
  await require(configFile).e2e.setupNodeEvents((event, handler) => { handlers[event] = handler }, {})
  const specs = given.map((relative) => ({ relative }))
  if (SEEN) await meet()
  handlers['before:run']({ cypressVersion: told.cypressVersion, browser: { name: 'electron', version: '150' }, config, specs })
  for (const spec of specs) {
    fs.appendFileSync(process.env.RUNNER_LOG, spec.relative + '\n')
    const startedAt = new Date().toISOString()
    running = spec
    handlers['before:spec'](spec)
    if (SLOW.split(',').includes(spec.relative)) await hang(spec.relative)
    if (spec.relative === DIES) for (const pid of [process.ppid, process.pid]) process.kill(pid, 'SIGKILL')
    for (let i = 0; i < Number(NOISE); i++) console.log('noise of ' + spec.relative)
    const failures = FAILS === 'every spec' ? 1 : 0
    const video = path.join(process.env.CYPRESS_VIDEOS_FOLDER, path.basename(spec.relative) + '.mp4')
    fs.mkdirSync(path.dirname(video), { recursive: true })
    fs.writeFileSync(video, 'video')
    const state = failures ? 'failed' : 'passed'
    const run = { stats: { startedAt, endedAt: new Date().toISOString(), duration: 7, failures }, video, tests: [{ title: ['t1'], state, duration: 5, attempts: [{ state }] }] }
    handlers['after:spec'](spec, run)
    told.runs.push({ ...run, spec })
    told.totalFailed += failures
  }
  if (SLOW === 'the end') await hang('the end')
  fs.writeFileSync(path.join(project, report), JSON.stringify(told))
}
main()
`

type stoppable struct {
	rerun

	given []string
}

func stoppableShard(t *testing.T, change func(yml string) string, more map[string]string) stoppable {
	t.Helper()
	files := map[string]string{"vtc.yml": change(specYML), "runner.sh": slowRunner, oddSpec: `<testcase name="odd" time="0.01"/>`}
	maps.Copy(files, more)
	dir, env := specProject(t, files)
	commitAll(t, dir, ".vtc/\nnode_modules/\n")
	s := stoppable{rerun: rerun{t: t, dir: dir, log: filepath.Join(t.TempDir(), "given")}}
	s.env = withEnv(env, "RUNNER_LOG="+s.log, "SLOW=", "DEAF=")
	r := cli(t, s.env, "spec", "plan", "api", "--shards", "1", "--json")
	if r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	var err error
	if s.plan, err = spec.ParsePlan([]byte(r.stdout)); err != nil {
		t.Fatal(err)
	}
	times := timing.File{Schema: timing.Schema, Splitter: s.plan.Splitter, Step: "api"}
	run := timing.Run{At: time.Now()}
	for _, p := range s.plan.Specs {
		run.Units = append(run.Units, timing.Result{Unit: p.Path, Milliseconds: 100_000, Pass: true})
	}
	if err := times.Record(run); err != nil {
		t.Fatal(err)
	}
	if err := timing.Write(filepath.Join(dir, ".vtc", "spec-times.json"), times); err != nil {
		t.Fatal(err)
	}
	if s.plan, err = spec.ParsePlan([]byte(cli(t, s.env, "spec", "plan", "api", "--shards", "1", "--json").stdout)); err != nil {
		t.Fatal(err)
	}
	s.given = s.plan.Shards[0].Specs
	return s
}

func eachSpec(yml string) string {
	return strings.Replace(yml, "          command: sh runner.sh {results} {specs}\n", "          command: sh runner.sh {results} {specs}\n          process: spec\n", 1)
}

func together(yml string) string { return yml }

func throughCypress(string) string { return cypressYML }

func standInFiles(t *testing.T) map[string]string {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil || testing.Short() {
		t.Skip("node is not on PATH, or short mode: skipping the Cypress driver")
	}
	return map[string]string{"node_modules/cypress/index.js": slowCypress, "node_modules/cypress/child.js": slowCypressChild, "cypress.config.js": "module.exports = { e2e: {} }\n"}
}

func (s stoppable) wait(names ...string) {
	s.t.Helper()
	for _, name := range names {
		path := filepath.Join(s.dir, filepath.FromSlash(name))
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(path); err == nil {
				break
			}
			if time.Now().After(deadline) {
				s.t.Fatalf("%s never came", name)
			}
		}
	}
}

func (s stoppable) start(name string, args ...string) (*exec.Cmd, *bytes.Buffer) {
	s.t.Helper()
	for _, old := range []string{".vtc/started", ".vtc/heard", ".vtc/go"} {
		s.remove(old)
	}
	ctx, cancel := context.WithTimeout(s.t.Context(), hungAfter)
	s.t.Cleanup(cancel)
	out := new(bytes.Buffer)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGQUIT) }
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = s.dir, s.env.Environ, out, out, time.Minute
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	return cmd, out
}

func (s stoppable) stop(signals ...syscall.Signal) (r result, took time.Duration) {
	s.t.Helper()
	cmd, out := s.start(os.Args[0], "spec", "test", "--shard", "0", "--earlier", ".vtc/earlier")
	s.wait(".vtc/started")
	began := time.Now()
	for i, sig := range signals {
		if i > 0 {
			s.wait(".vtc/heard")
		}
		if err := cmd.Process.Signal(sig); err != nil {
			s.t.Fatal(err)
		}
	}
	_ = cmd.Wait()
	return result{code: cmd.ProcessState.ExitCode(), stdout: out.String()}, time.Since(began)
}

func (s stoppable) left() (got spec.Results, rec spec.Record) {
	s.t.Helper()
	return s.leftBy(0)
}

func (s stoppable) leftBy(shard int) (got spec.Results, rec spec.Record) {
	s.t.Helper()
	dir := filepath.Join(s.dir, s.record(shard))
	raw, err := os.ReadFile(filepath.Join(dir, "record.json"))
	if err != nil {
		s.t.Fatal(err)
	}
	if rec, err = spec.ParseRecord(raw); err != nil {
		s.t.Fatal(err)
	}
	return shardResults(s.t, dir), rec
}

func (s stoppable) checkStopped(r result, reason string, ran int) {
	s.t.Helper()
	dir := filepath.Join(s.dir, s.record(0))
	got, rec := s.left()
	ended, idle := slices.Sorted(slices.Values(s.given[:ran])), s.given[ran:]
	if r.code != app.ExitFail || rec.ExitCode != app.ExitFail || len(got.Problems) != 0 || !slices.Equal(got.Paths(), ended) || slices.ContainsFunc(got.Specs, spec.SpecResult.Failed) {
		s.t.Errorf("want exit 1 and the results of %q, got %d, %+v, %+v\n%s", ended, r.code, rec, got, r.stdout)
	}
	if got.NotRun == nil || got.NotRun.Reason != reason || !slices.Equal(got.NotRun.Specs, idle) {
		s.t.Fatalf("want %q and %q, got %+v\n%s", reason, idle, got.NotRun, r.stdout)
	}
	if all := int64(len(idle)) * 100_000; got.NotRun.SavedMS == nil || *got.NotRun.SavedMS > all || *got.NotRun.SavedMS < all-50_000 {
		s.t.Errorf("want the recorded time of what did not run, less what the running one took: got %+v", got.NotRun)
	}
	if want := "shard 0 of 1: FAIL (" + got.NotRun.String() + ")"; !strings.Contains(r.stdout, want) {
		s.t.Errorf("want %q in\n%s", want, r.stdout)
	}
	junit, err := os.ReadFile(filepath.Join(dir, "junit.xml"))
	if err != nil || strings.Contains(string(junit), "<failure") || strings.Contains(string(junit), "<error") || strings.Count(string(junit), "<testsuite ") != ran {
		s.t.Errorf("junit.xml holds what ended and nothing else: %v\n%s", err, junit)
	}
	times, err := timing.Read(filepath.Join(dir, "times.json"))
	if err != nil || !slices.Equal(slices.Sorted(maps.Keys(times.Units)), ended) || len(times.Startup) != 0 {
		s.t.Errorf("times.json holds the time of what ended and nothing else: %+v, %v", times, err)
	}
	_, told := progressOf(s.t, dir)
	last := map[string]string{}
	for _, line := range told[1 : len(told)-1] {
		status, path, _ := strings.Cut(strings.TrimPrefix(line, "spec "), " ")
		last[path] = status
	}
	for i, p := range s.given {
		if want := map[bool]string{true: "passed", false: "not_run"}[i < ran]; last[strings.Join(strings.Fields(p), " ")] != want {
			s.t.Errorf("want %s as the last word on %s, got\n%s", want, p, strings.Join(told, "\n"))
		}
	}
	if told[len(told)-1] != "end failed" {
		s.t.Errorf("the progress file must end: %q", told)
	}
	summary := filepath.Join(s.t.TempDir(), "summary.md")
	check := cli(s.t, s.env, "spec", "check", ".vtc/spec-plan.json", s.record(0), "--summary", summary)
	if want := "FAIL     shard 0 " + got.NotRun.String() + " (fix: "; check.code != app.ExitFail || strings.Count(check.stdout, "FAIL ") != 1 || !strings.Contains(check.stdout, want) {
		s.t.Errorf("want exit 1 and only %q, got %d\n%s", want, check.code, check.stdout)
	}
	if md, err := os.ReadFile(summary); err != nil || !strings.Contains(string(md), reason+", and did not run "+strconv.Itoa(len(idle))+" spec") {
		s.t.Errorf("the summary must say it as well: %v\n%s", err, md)
	}
}

func (s stoppable) goesOn(ran int) {
	s.t.Helper()
	s.keep(0)
	if err := os.RemoveAll(s.log); err != nil {
		s.t.Fatal(err)
	}
	s.env = withEnv(s.env, "SLOW=", "DEAF=")
	r := cli(s.t, s.env, "spec", "test", "--shard", "0", "--earlier", ".vtc/earlier")
	again, err := os.ReadFile(s.log)
	if err != nil || r.code != app.ExitOK || !slices.Equal(strings.Fields(string(again)), strings.Fields(strings.Join(s.given[ran:], " "))) {
		s.t.Errorf("want a rerun of %q only, got %d, %v\n%s\n%s%s", s.given[ran:], r.code, err, again, r.stdout, r.stderr)
	}
	if check := cli(s.t, s.env, "spec", "check", ".vtc/spec-plan.json", s.record(0)); check.code != app.ExitOK || !strings.Contains(check.stdout, fmt.Sprintf("every one of the %d specs ran exactly once", len(s.given))) {
		s.t.Errorf("check: %d\n%s", check.code, check.stdout)
	}
}

const wellUnderGitHubsLimit = 5 * time.Second

func TestACancelledShardKeepsWhatEndedAndARerunGoesOn(t *testing.T) {
	for name, c := range map[string]struct {
		change func(string) string
		signal syscall.Signal
		ran    int
	}{
		"a process for each spec": {eachSpec, syscall.SIGINT, 3},
		"one process for all":     {together, syscall.SIGTERM, 0},
		"Cypress":                 {throughCypress, syscall.SIGINT, 3},
	} {
		t.Run(name, func(t *testing.T) {
			var more map[string]string
			if name == "Cypress" {
				more = standInFiles(t)
			}
			s := stoppableShard(t, c.change, more)
			s.env = withEnv(s.env, "SLOW="+s.given[3])
			r, took := s.stop(c.signal)
			if took > wellUnderGitHubsLimit {
				t.Errorf("the record came %s after the signal", took)
			}
			s.checkStopped(r, "was cancelled", c.ran)
			if got, _ := s.left(); name == "Cypress" {
				for _, one := range got.Specs {
					if _, err := os.Stat(filepath.Join(s.dir, s.record(0), filepath.FromSlash(one.Video))); err != nil || one.Video == "" || *one.MS != 7 || one.EndedAt == nil {
						t.Errorf("a spec that ended keeps its media and its times: %+v, %v", one, err)
					}
				}
			}
			s.goesOn(c.ran)
		})
	}
}

func TestATestToolThatIgnoresTheCancelIsKilled(t *testing.T) {
	for name, c := range map[string]struct {
		change  func(string) string
		signals []syscall.Signal
		ran     int
		within  time.Duration
	}{
		"soon":               {eachSpec, []syscall.Signal{syscall.SIGINT}, 2, wellUnderGitHubsLimit},
		"at once when asked": {together, []syscall.Signal{syscall.SIGINT, syscall.SIGTERM}, 0, 2500 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			s := stoppableShard(t, c.change, nil)
			s.env = withEnv(s.env, "SLOW="+s.given[2], "DEAF=1")
			r, took := s.stop(c.signals...)
			if took > c.within {
				t.Errorf("want the end within %s of the signal, got %s", c.within, took)
			}
			s.checkStopped(r, "was cancelled", c.ran)
		})
	}
}

func TestACancelAfterEverySpecEndedLeavesACompleteRecord(t *testing.T) {
	complete := func(s stoppable, code int, out string) {
		s.t.Helper()
		if got, rec := s.left(); code != app.ExitOK || rec.ExitCode != app.ExitOK || len(got.Specs) != len(s.given) || got.Failed() || !strings.Contains(out, "shard 0 of 1: PASS") {
			s.t.Errorf("want a complete record, got %d, %+v, %+v\n%s", code, rec, got, out)
		}
		if check := cli(s.t, s.env, "spec", "check", ".vtc/spec-plan.json", s.record(0)); check.code != app.ExitOK {
			s.t.Errorf("check: %d\n%s", check.code, check.stdout)
		}
	}
	for name, change := range map[string]func(string) string{"a process for each spec": eachSpec, "one process for all": together} {
		t.Run(name, func(t *testing.T) {
			s := stoppableShard(t, change, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.env.Registry.Executors["local"] = cancelsAfter{s.env.Registry.Executors["local"], s.given[len(s.given)-1], cancel}
			var out bytes.Buffer
			code := app.Run(ctx, s.env, []string{"spec", "test", "--shard", "0"}, &out, &out)
			if ctx.Err() == nil {
				t.Fatal("nothing was cancelled")
			}
			complete(s, code, out.String())
		})
	}
	t.Run("Cypress while it closes", func(t *testing.T) {
		s := stoppableShard(t, throughCypress, standInFiles(t))
		s.env = withEnv(s.env, "SLOW=the end")
		r, _ := s.stop(syscall.SIGINT)
		complete(s, r.code, r.stdout)
		if times, err := timing.Read(filepath.Join(s.dir, s.record(0), "times.json")); err != nil || len(times.Units) != len(s.given) || len(times.Startup) != 0 {
			t.Errorf("a run that did not close teaches no time to start: %+v, %v", times, err)
		}
	})
}

type cancelsAfter struct {
	port.Executor

	last   string
	cancel context.CancelFunc
}

func (e cancelsAfter) Execute(ctx context.Context, inv port.Invocation) port.Outcome {
	out := e.Executor.Execute(ctx, inv)
	if strings.HasSuffix(inv.Step.Run[0], spec.Quote(e.last)) {
		e.cancel()
	}
	return out
}

func TestAShardWhoseShellDiedIsCancelledInCI(t *testing.T) {
	line := `"$0" spec test --shard 0; echo "the shell went on"`
	s := stoppableShard(t, eachSpec, nil)
	s.env = withEnv(s.env, "SLOW="+s.given[1], "CI=true")
	shell, out := s.start("sh", "-c", line, os.Args[0])
	s.wait(".vtc/started")
	if err := shell.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = shell.Wait()
	s.wait(s.record(0) + "/record.json")
	s.checkStopped(result{code: app.ExitFail, stdout: out.String()}, "was cancelled", 1)

	s.env = withEnv(s.env, "CI=")
	s.remove(s.record(0))
	shell, _ = s.start("sh", "-c", line, os.Args[0])
	s.wait(".vtc/started")
	if err := shell.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	s.put(".vtc/go", "")
	_ = shell.Wait()
	s.wait(s.record(0) + "/record.json")
	if got, rec := s.left(); rec.ExitCode != app.ExitOK || len(got.Specs) != len(s.given) {
		t.Errorf("outside CI a shard goes on when its shell ends: %+v, %+v", rec, got)
	}
}

func TestAShardCancelledWhileItListsItsSpecsKeepsTheEarlierOnes(t *testing.T) {
	slowList := `          list: "if [ -n \"$SLOW\" ]; then echo x > .vtc/started; sleep 60; fi; find tests -name '*.spec'"` + "\n"
	s := stoppableShard(t, func(yml string) string {
		return strings.Replace(eachSpec(yml), "          files: [\"tests/**/*.spec\"]\n", slowList, 1)
	}, nil)
	if r := cli(t, withEnv(s.env, "FAILS="+s.given[1]), "spec", "test", "--shard", "0", "--earlier", ".vtc/earlier"); r.code != app.ExitFail {
		t.Fatalf("a first attempt with a failed spec: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	s.keep(0)
	s.env = withEnv(s.env, "SLOW=the list")
	r, took := s.stop(syscall.SIGTERM)
	got, _ := s.left()
	if r.code != app.ExitFail || took > wellUnderGitHubsLimit || len(got.Specs) != len(s.given)-1 || got.NotRun == nil || !slices.Equal(got.NotRun.Specs, s.given[1:2]) || got.NotRun.Reason != "was cancelled" || len(got.Problems) != 0 {
		t.Errorf("want what passed before and %s as not run, got %d after %s, %+v\n%s", s.given[1], r.code, took, got, r.stdout)
	}
}

func TestAShardThatReachesTheTimeoutOfItsStepKeepsWhatEnded(t *testing.T) {
	for name, change := range map[string]func(string) string{"a process for each spec": eachSpec, "one process for all": together} {
		t.Run(name, func(t *testing.T) {
			s := stoppableShard(t, func(yml string) string {
				return strings.Replace(change(yml), "        run: sh runner.sh .\n", "        run: sh runner.sh .\n        timeout: 1500ms\n", 1)
			}, nil)
			slow := s.given[2]
			r := cli(t, withEnv(s.env, "SLOW="+slow), "spec", "test", "--shard", "0")
			got, _ := s.left()
			if r.code != app.ExitFail || got.NotRun == nil || !slices.Contains(got.NotRun.Specs, slow) || len(got.Specs)+len(got.NotRun.Specs) != len(s.given) || len(got.Problems) != 0 ||
				!strings.Contains(r.stdout, fmt.Sprintf("shard 0 of 1: FAIL (ran out of its timeout of 1.5s, and did not run %d spec", len(got.NotRun.Specs))) {
				t.Errorf("got %d, %+v\n%s%s", r.code, got, r.stdout, r.stderr)
			}
			check := cli(t, s.env, "spec", "check", ".vtc/spec-plan.json", s.record(0))
			if check.code != app.ExitFail || !strings.Contains(check.stdout, "(fix: raise timeout of the step or plan more shards, ") {
				t.Errorf("check: %d\n%s", check.code, check.stdout)
			}
		})
	}
}
