package spec_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

const standIn = `const fs = require('fs')
const path = require('path')
const { spawnSync } = require('child_process')

exports.cli = {
  parseRunArguments: async (words) => {
    const at = words.indexOf('--config-file')
    return at < 0 ? { words } : { words, configFile: words[at + 1] }
  },
}

exports.run = async (options) => {
  fs.appendFileSync('asked', JSON.stringify({ ...options, videos: process.env.CYPRESS_VIDEOS_FOLDER }) + '\n')
  const recorded = JSON.parse(fs.readFileSync('recorded.json', 'utf8'))
  if (!options.configFile || recorded.status === 'failed') return recorded
  const configFile = path.resolve(options.configFile)
  const child = spawnSync(process.execPath, [path.join(__dirname, 'config.js'), configFile, process.cwd()], { cwd: path.dirname(configFile), stdio: 'inherit' })
  return child.status === 0 ? recorded : { status: 'failed', failures: 1, message: 'Could not find Cypress test run results' }
}
`

const standInConfig = `const fs = require('fs')
const path = require('path')
const { pathToFileURL } = require('url')

const [configFile, project] = process.argv.slice(2)
const keepsAll = process.env.STAND_IN_KEEPS === 'all'
const handlers = {}

const on = (event, handler) => {
  const before = handlers[event]
  handlers[event] = before && keepsAll ? async (...args) => { await before(...args); await handler(...args) } : handler
}

const fire = async (event, ...args) => handlers[event] && handlers[event](...args)

const main = async () => {
  const loaded = await import(pathToFileURL(configFile).href)
  const { setupNodeEvents } = (loaded.default || loaded).e2e
  const { runs, config, cypressVersion, browserName, browserVersion } = JSON.parse(fs.readFileSync(path.join(project, 'recorded.json'), 'utf8'))
  const returned = setupNodeEvents && await setupNodeEvents(on, { configFile })
  fs.writeFileSync(path.join(project, 'returned.json'), JSON.stringify({ ...returned }))
  await fire('before:run', { config, cypressVersion, browser: { name: browserName, version: browserVersion }, specs: runs.map((run) => run.spec) })
  for (const run of runs) {
    await fire('before:spec', run.spec)
    const stopped = run.spec.relative === process.env.STAND_IN_STOPS_IN
    while (stopped && !fs.existsSync(path.join(project, 'go'))) await new Promise((resolve) => setTimeout(resolve, 5))
    await fire('after:spec', run.spec, stopped ? { ...run, error: 'the browser just crashed', tests: null } : run)
  }
}

main().catch((error) => {
  console.error(error)
  process.exitCode = 1
})
`

type drivenRun struct {
	got      spec.Results
	code     int
	dir      string
	record   string
	asked    []asked
	progress []spec.ProgressLine
	log      string
}

type asked struct {
	Words      []string
	Spec       string
	Videos     string
	ConfigFile string
}

func drive(t *testing.T, recording string, files, planned []string, more map[string]string, args ...string) drivenRun {
	t.Helper()
	given := map[string][]string{"files": files, "args": args}
	if most := more["max-failures"]; most != "" {
		given["max-failures"] = []string{most}
	}
	o := parse(t, spec.Cypress, given)
	node, err := exec.LookPath("node")
	if err != nil || testing.Short() {
		t.Skip("node is not on PATH, or short mode: skipping the Cypress driver")
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "cypress", recording+".json"))
	if err != nil {
		t.Fatal(err)
	}
	run := drivenRun{dir: t.TempDir(), record: t.TempDir()}
	results := t.TempDir()
	media := filepath.ToSlash(filepath.Join(run.record, "results-files")) + "/"
	write(t, run.dir, map[string]string{"node_modules/cypress/index.js": standIn, "node_modules/cypress/config.js": standInConfig,
		"recorded.json": strings.ReplaceAll(string(raw), "/home/runner/work/_temp/cy/cypress/", media)})
	write(t, results, map[string]string{"vtc.cjs": spec.CypressDriver})
	write(t, run.dir, more)
	for _, p := range planned {
		write(t, run.dir, map[string]string{p: ""})
	}
	for _, p := range []string{"videos/pass.cy.js.mp4", "screenshots/pass.cy.js/total.png", "screenshots/fail.cy.js/fails on every attempt (failed) (attempt 2).png"} {
		write(t, run.record, map[string]string{"results-files/" + p: ""})
	}
	start, err := json.Marshal(map[string]any{"args": append([]string{}, args...), "max": o.MaxFailures})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), node, append([]string{filepath.Join(results, "vtc.cjs"), string(start)}, planned...)...)
	cmd.Dir = run.dir
	cmd.Env = append(os.Environ(), "VTC_RESULTS="+filepath.Join(run.record, "results.json"), "STAND_IN_KEEPS="+more["keeps"])
	if _, watched := more["progress"]; watched {
		cmd.Env = append(cmd.Env, spec.ProgressEnv+"="+filepath.Join(run.dir, "progress"))
	}
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	run.code, run.log = cmd.ProcessState.ExitCode(), string(out)
	run.got, err = o.Collect(run.dir, results, run.record, planned, planned)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	run.asked, run.progress = linesOf[asked](t, filepath.Join(run.dir, "asked")), linesOf[spec.ProgressLine](t, filepath.Join(run.dir, "progress"))
	return run
}

func linesOf[T any](t *testing.T, path string) []T {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []T
	for line := range strings.Lines(string(raw)) {
		var one T
		if err := json.Unmarshal([]byte(line), &one); err != nil {
			t.Fatalf("%s: %v in %q", path, err, line)
		}
		out = append(out, one)
	}
	return out
}

func specOf(t *testing.T, r spec.Results, path string) spec.SpecResult {
	t.Helper()
	i := slices.IndexFunc(r.Specs, func(s spec.SpecResult) bool { return s.Path == path })
	if i < 0 {
		t.Fatalf("no result of %s in %+v", path, r)
	}
	return r.Specs[i]
}

func TestTheDriverAsksForItsSpecsInFoldersOfItsOwn(t *testing.T) {
	planned := []string{"cypress/e2e/pass.cy.js", "cypress/e2e/retry.cy.js"}
	run := drive(t, "green", []string{"cypress/e2e/*.cy.js"}, planned, map[string]string{"cypress.config.js": "module.exports = { e2e: {} }"}, "--browser", "chrome")
	if len(run.asked) != 1 || !slices.Equal(run.asked[0].Words, []string{"cypress", "run", "--browser", "chrome"}) || run.asked[0].Spec != strings.Join(planned, ",") ||
		run.asked[0].Videos != filepath.Join(run.record, "results-files", "videos") || run.asked[0].ConfigFile != "" {
		t.Errorf("got %+v", run.asked)
	}
}

const watchfulSetup = `(on, config) => {
  const note = (line) => fs.appendFileSync('handled', line + '\n')
  note('setup ' + config.configFile)
  on('before:spec', (spec) => note('before ' + spec.relative))
  on('after:spec', (spec) => note('after ' + spec.relative))
  return { ...config, changed: true }
}`

func (r drivenRun) names(told, own string) bool {
	got, err := os.Stat(told)
	want, errWant := os.Stat(filepath.Join(r.dir, own))
	return err == nil && errWant == nil && filepath.IsAbs(told) && os.SameFile(got, want)
}

func handled(t *testing.T, run drivenRun, own string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(run.dir, filepath.Dir(own), "handled"))
	if err != nil {
		t.Fatal(err)
	}
	first, rest, _ := strings.Cut(string(raw), "\n")
	if told := strings.TrimPrefix(first, "setup "); !run.names(told, own) {
		t.Errorf("setupNodeEvents of the project must get the absolute path of %s, got %q", own, told)
	}
	return rest
}

func TestCypressTellsEachSpecAsItRunsAndKeepsTheConfiguration(t *testing.T) {
	planned := []string{"cypress/e2e/pass.cy.js", "cypress/e2e/retry.cy.js"}
	common, module := "const fs = require('fs')\nmodule.exports = { e2e: { setupNodeEvents: "+watchfulSetup+" } }\n", "const fs = await import('fs')\nexport default { e2e: { setupNodeEvents: "+watchfulSetup+" } }\n"
	for name, c := range map[string]struct {
		more map[string]string
		args []string
	}{
		"CommonJS":                  {more: map[string]string{"cypress.config.js": common}},
		"the last handler wins":     {more: map[string]string{"cypress.config.js": common, "keeps": "last"}},
		"a module":                  {more: map[string]string{"cypress.config.mjs": module}},
		"a module by package.json":  {more: map[string]string{"cypress.config.js": module, "package.json": `{"type":"module"}`}},
		"CommonJS inside a module":  {more: map[string]string{"cypress.config.cjs": common, "package.json": `{"type":"module"}`}},
		"a module by a folder up":   {more: map[string]string{"ci #1 100%/cypress.config.js": module, "package.json": `{"type":"module"}`}, args: []string{"--config-file", "ci #1 100%/cypress.config.js"}},
		"another file in a folder":  {more: map[string]string{"cypress.config.js": "throw new Error('not this one')", "ci/it's.config.js": common}, args: []string{"--config-file", "ci/it's.config.js"}},
		"no handler of the project": {more: map[string]string{"cypress.config.js": "module.exports = { e2e: {} }"}},
	} {
		t.Run(name, func(t *testing.T) {
			c.more["progress"] = ""
			if c.more["keeps"] == "" {
				c.more["keeps"] = "all"
			}
			run := drive(t, "green", []string{"cypress/e2e/*.cy.js"}, planned, c.more, c.args...)
			if run.code != 0 || run.got.Failed() || len(run.asked) != 1 {
				t.Fatalf("exit %d, %q, asked %+v\n%s", run.code, run.got.Problems, run.asked, run.log)
			}
			var told []string
			for i, l := range run.progress {
				told = append(told, l.Status+" "+l.Spec)
				if l.At.IsZero() {
					t.Errorf("line %d has no time: %+v", i, l)
				}
			}
			if want := []string{"running " + planned[0], "passed " + planned[0], "running " + planned[1], "passed " + planned[1]}; !slices.Equal(told, want) {
				t.Errorf("got %q, want %q", told, want)
			}
			own := "cypress.config" + filepath.Ext(slices.Sorted(maps.Keys(c.more))[0])
			if len(c.args) > 0 {
				own = c.args[1]
			}
			if got := run.asked[0].ConfigFile; filepath.Base(got) != filepath.Base(own) {
				t.Errorf("a test sees the name of the file that Cypress starts with, which must be the one of %s: got %s", own, got)
			}
			if name == "no handler of the project" {
				return
			}
			if got, want := handled(t, run, own), "before "+planned[0]+"\nafter "+planned[0]+"\nbefore "+planned[1]+"\nafter "+planned[1]+"\n"; got != want {
				t.Errorf("the handlers of the project: got\n%s\nwant\n%s", got, want)
			}
			var returned struct {
				Changed    bool
				ConfigFile string
			}
			if raw, err := os.ReadFile(filepath.Join(run.dir, "returned.json")); err != nil || json.Unmarshal(raw, &returned) != nil || !returned.Changed || !run.names(returned.ConfigFile, own) {
				t.Errorf("Cypress must get what the project returns, as it is: %+v, %v", returned, err)
			}
		})
	}
}

func TestCypressFindsTheTypeScriptOfTheProjectFromTheFileOfVtc(t *testing.T) {
	planned := []string{"cypress/e2e/pass.cy.js"}
	const compiler = "node_modules/typescript/package.json"
	for name, c := range map[string]struct {
		file, options string
		args          []string
	}{
		"beside its configuration":         {file: "cypress.config.js", options: "tsconfig.json"},
		"in a folder above":                {file: "ci/own.config.js", options: "tsconfig.json", args: []string{"--config-file", "ci/own.config.js"}},
		"the options are the ones nearest": {file: "ci/own.config.js", options: "ci/tsconfig.json", args: []string{"--config-file", "ci/own.config.js"}},
	} {
		t.Run(name, func(t *testing.T) {
			run := drive(t, "green", []string{"cypress/e2e/*.cy.js"}, planned, map[string]string{"progress": "", c.file: "module.exports = { e2e: {} }", compiler: "{}", "tsconfig.json": "{}", c.options: "{}"}, c.args...)
			if len(run.asked) != 1 {
				t.Fatalf("asked %+v\n%s", run.asked, run.log)
			}
			dir := filepath.Dir(run.asked[0].ConfigFile)
			var options struct{ Extends string }
			raw, err := os.ReadFile(filepath.Join(dir, "tsconfig.json"))
			if err != nil || json.Unmarshal(raw, &options) != nil || !run.names(filepath.Join(dir, options.Extends), c.options) {
				t.Errorf("a tsconfig.json beside the file of vtc must extend %s: %s, %v", c.options, raw, err)
			}
			if !run.names(filepath.Join(dir, compiler), compiler) {
				t.Errorf("no TypeScript is found from %s", dir)
			}
		})
	}
}

func TestTheProgressOfCypressAgreesWithItsResults(t *testing.T) {
	for recording, planned := range map[string][]string{
		"green": {"cypress/e2e/pass.cy.js", "cypress/e2e/retry.cy.js"}, "broken": {"broken/compile.cy.js", "broken/empty.cy.js", "broken/fail.cy.js", "broken/hook.cy.js"},
		"crash": {"cypress/e2e/retry.cy.js", "cypress/e2e/zcrash.cy.js"},
	} {
		run := drive(t, recording, []string{"*/**/*.cy.js"}, planned, map[string]string{"cypress.config.js": "module.exports = { e2e: {} }", "progress": "", "keeps": "all"})
		ended := 0
		for _, l := range run.progress {
			if l.Status == "running" {
				continue
			}
			ended++
			got, err := json.Marshal(l)
			want, wantErr := json.Marshal(specOf(t, run.got, l.Spec).Progress(l.At))
			if err != nil || wantErr != nil || string(got) != string(want) {
				t.Errorf("%s: the line of Cypress and the one of its results differ:\n%s\n%s", recording, got, want)
			}
		}
		if ended != len(planned) || len(run.progress) != 2*ended {
			t.Errorf("%s: want a start and an end of each of %d specs, got %+v\n%s", recording, len(planned), run.progress, run.log)
		}
	}
}

func TestCypressStartsNoOtherSpecOnceEnoughFailed(t *testing.T) {
	planned := []string{"broken/compile.cy.js", "broken/empty.cy.js", "broken/fail.cy.js", "broken/hook.cy.js"}
	config := "const fs = require('fs')\nmodule.exports = { e2e: { setupNodeEvents: " + watchfulSetup + " } }\n"
	whole := drive(t, "broken", []string{"broken/*.cy.js"}, planned, nil)
	for most, ran := range map[string]int{"1": 1, "2": 3, "3": 4} {
		for _, keeps := range []string{"all", "last"} {
			run := drive(t, "broken", []string{"broken/*.cy.js"}, planned, map[string]string{"cypress.config.js": config, "keeps": keeps, "max-failures": most})
			if run.code != 1 || len(run.asked) != 1 || len(run.got.Problems) != 0 || !slices.Equal(run.got.Paths(), planned[:ran]) {
				t.Fatalf("max-failures %s: exit %d, asked %d times, ran %v, %q\n%s", most, run.code, len(run.asked), run.got.Paths(), run.got.Problems, run.log)
			}
			if !reflect.DeepEqual(run.got.Specs, whole.got.Specs[:ran]) || run.got.RunnerVersion != whole.got.RunnerVersion || !reflect.DeepEqual(run.got.Browser, whole.got.Browser) || !reflect.DeepEqual(run.got.Pattern, whole.got.Pattern) {
				t.Errorf("max-failures %s: what ran must be told as in a whole run:\n%+v\n%+v", most, run.got, whole.got)
			}
			if idle := run.got.NotRun; (ran == 4) != (idle == nil) || (idle != nil && (!slices.Equal(idle.Specs, planned[ran:]) || !strings.HasPrefix(idle.Reason, "stopped after "+most+" failed spec"))) {
				t.Errorf("max-failures %s: got %+v", most, idle)
			}
			want := ""
			for _, p := range planned[:ran] {
				want += "before " + p + "\nafter " + p + "\n"
			}
			if got := handled(t, run, "cypress.config.js"); got != want {
				t.Errorf("max-failures %s: the handlers of the project must see only what ran: got\n%s\nwant\n%s", most, got, want)
			}
		}
	}
	flaky := drive(t, "green", []string{"cypress/e2e/*.cy.js"}, []string{"cypress/e2e/pass.cy.js", "cypress/e2e/retry.cy.js"},
		map[string]string{"cypress.config.js": "module.exports = { e2e: {} }", "max-failures": "1", "recorded.json": backwards(t, "green")})
	if len(flaky.got.Specs) != 2 || !flaky.got.Specs[1].Flaky() || flaky.got.NotRun != nil || flaky.code != 0 {
		t.Errorf("a spec that passed on a retry did not fail: %+v\n%s", flaky.got, flaky.log)
	}
}

func backwards(t *testing.T, recording string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "cypress", recording+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	runs, _ := recorded["runs"].([]any)
	slices.Reverse(runs)
	out, err := json.Marshal(recorded)
	if err != nil || len(runs) < 2 {
		t.Fatalf("%d runs, %v", len(runs), err)
	}
	return string(out)
}

func TestAConfigurationThatVtcCannotWrapRunsAsItIs(t *testing.T) {
	planned := []string{"cypress/e2e/pass.cy.js", "cypress/e2e/retry.cy.js"}
	for name, c := range map[string]struct {
		more  map[string]string
		calls int
		log   string
	}{
		"no configuration": {map[string]string{}, 1, ""},
		"two of them":      {map[string]string{"cypress.config.js": "", "cypress.config.ts": ""}, 1, ""},
		"one that throws":  {map[string]string{"cypress.config.js": "throw new Error('needs a variable')"}, 2, "needs a variable"},
		"not an object":    {map[string]string{"cypress.config.js": "module.exports = () => ({ e2e: {} })"}, 2, "vtc: Cypress did not start with the configuration that vtc puts around the one of the project; starting it with the one of the project, so progress.ndjson tells of its specs only at the end, a cancelled shard keeps none of them, and max-failures does not stop it\n"},
	} {
		c.more["progress"], c.more["max-failures"] = "", "1"
		run := drive(t, "green", []string{"cypress/e2e/*.cy.js"}, planned, c.more)
		if run.code != 0 || run.got.Failed() || len(run.got.Specs) != 2 || len(run.asked) != c.calls || run.asked[c.calls-1].ConfigFile != "" || !strings.Contains(run.log, c.log) || len(run.progress) != 0 {
			t.Errorf("%s: exit %d, %q, asked %+v, told %+v\n%s", name, run.code, run.got.Problems, run.asked, run.progress, run.log)
		}
	}
}

func TestResultsHoldWhatCypressTold(t *testing.T) {
	run := drive(t, "green", []string{"cypress/e2e/*.cy.js"}, []string{"cypress/e2e/pass.cy.js", "cypress/e2e/retry.cy.js"}, nil)
	want := []string{"cypress/e2e/pass.cy.js › sums › adds=pass", "cypress/e2e/pass.cy.js › sums › divides=skip", "cypress/e2e/pass.cy.js › sums › of big numbers › adds=pass",
		"cypress/e2e/retry.cy.js › passes on the second attempt=pass"}
	if run.code != 0 || run.got.Failed() || !slices.Equal(names(run.got), want) {
		t.Errorf("exit %d, got %q %q", run.code, names(run.got), run.got.Problems)
	}
	if run.got.RunnerVersion != "16.6.0" || *run.got.Browser != (spec.Browser{Name: "electron", Version: "150.0.7871.250"}) || !slices.Equal(run.got.Pattern.Exclude, []string{"*.hot-update.js"}) {
		t.Errorf("got %+v", run.got)
	}
	pass, retry := run.got.Specs[0], run.got.Specs[1]
	if *pass.MS != 304 || pass.StartedAt.Format("15:04:05.000") != "20:43:50.974" || pass.Video != "results-files/videos/pass.cy.js.mp4" || len(pass.Screenshots) != 1 ||
		pass.Screenshots[0].Path != "results-files/screenshots/pass.cy.js/total.png" || pass.Screenshots[0].Width != 1000 || !slices.Equal(pass.Tests[2].Title, []string{"sums", "of big numbers", "adds"}) {
		t.Errorf("got %+v", pass)
	}
	if !retry.Tests[0].Flaky() || retry.Tests[0].State != "passed" || retry.Video != "" || len(retry.Screenshots) != 0 {
		t.Errorf("a retried test is flaky, and media with no file is absent: %+v", retry)
	}
}

func TestEveryWayACypressSpecFailsIsKept(t *testing.T) {
	planned := []string{"broken/compile.cy.js", "broken/empty.cy.js", "broken/fail.cy.js", "broken/hook.cy.js"}
	run := drive(t, "broken", []string{"broken/*.cy.js"}, planned, nil)
	want := []string{"broken/fail.cy.js › fails on every attempt=fail", "broken/fail.cy.js › passes after it=pass", "broken/hook.cy.js › a broken hook › never starts=fail",
		"broken/hook.cy.js › a broken hook › never starts either=skip"}
	if run.code != 1 || len(run.got.Problems) != 0 || !slices.Equal(names(run.got), want) {
		t.Errorf("exit %d, got %q %q", run.code, names(run.got), run.got.Problems)
	}
	if s := specOf(t, run.got, "broken/compile.cy.js"); !s.Failed() || !strings.Contains(s.Error, "we found an error preparing this test file") {
		t.Errorf("a spec that does not compile: %+v", s)
	}
	if s := specOf(t, run.got, "broken/empty.cy.js"); s.Failed() || len(s.Tests) != 0 {
		t.Errorf("a spec with no test: %+v", s)
	}
	if s := specOf(t, run.got, "broken/fail.cy.js"); !slices.Equal(s.Tests[0].Attempts, []string{"failed", "failed"}) || !strings.Contains(s.Tests[0].Message, "expected 'left' to equal 'right'") ||
		len(s.Screenshots) != 1 || s.Screenshots[0].Name != "" {
		t.Errorf("a failed test: %+v", s)
	}
}

func TestACrashedBrowserFailsItsSpec(t *testing.T) {
	run := drive(t, "crash", []string{"cypress/e2e/*.cy.js"}, []string{"cypress/e2e/retry.cy.js", "cypress/e2e/zcrash.cy.js"}, nil)
	if s := specOf(t, run.got, "cypress/e2e/zcrash.cy.js"); run.code != 1 || !strings.Contains(s.Error, "just crashed") || !s.Failed() || s.Video != "" {
		t.Errorf("exit %d, got %+v", run.code, s)
	}
}

func TestARunCypressRefusesProvesNothing(t *testing.T) {
	run := drive(t, "refused", []string{"cypress/e2e/*.cy.js"}, []string{"cypress/e2e/pass.cy.js"}, nil)
	all := strings.Join(run.got.Problems, "\n")
	if run.code != 1 || !run.got.Failed() || !strings.Contains(all, "Could not find Cypress test run results (fix: ") || !strings.Contains(all, "no result of cypress/e2e/pass.cy.js (fix: ") {
		t.Errorf("exit %d, got %q", run.code, all)
	}
}

func TestASpecThatOnlyCypressSelectsIsAProblem(t *testing.T) {
	planned := []string{"cypress/e2e/pass.cy.js", "cypress/e2e/retry.cy.js"}
	run := drive(t, "green", []string{"cypress/e2e/*.cy.js"}, planned, map[string]string{"cypress/e2e/new.cy.ts": "", "cypress/e2e/new.hot-update.js": "", "other/a.cy.js": ""})
	if len(run.got.Problems) != 1 || !strings.HasPrefix(run.got.Problems[0], "the specPattern of Cypress selects cypress/e2e/new.cy.ts, and no glob of files does (fix: ") {
		t.Errorf("got %q", run.got.Problems)
	}
	component := drive(t, "component", []string{"src/*.cy.js"}, []string{"src/a.cy.js"}, map[string]string{"src/deep/b.cy.js": "", "src/__snapshots__/c.cy.js": ""}, "--component")
	if len(component.got.Problems) != 1 || !strings.HasPrefix(component.got.Problems[0], "the specPattern of Cypress selects src/deep/b.cy.js, and no glob of files does (fix: ") ||
		!strings.Contains(component.got.Problems[0], "Cypress leaves the end-to-end specs out of a component run without telling") {
		t.Errorf("got %q", component.got.Problems)
	}
}

func patternProblems(t *testing.T, dir string, include, exclude []string, ran ...string) string {
	t.Helper()
	runs := []map[string]string{}
	for _, p := range ran {
		runs = append(runs, map[string]string{"spec": p})
	}
	raw, err := json.Marshal(map[string]any{"include": include, "exclude": exclude, "runs": runs})
	if err != nil {
		t.Fatal(err)
	}
	results := t.TempDir()
	write(t, results, map[string]string{"cypress.json": string(raw)})
	got, err := parse(t, spec.Cypress, map[string][]string{"files": {"none"}}).Collect(dir, results, t.TempDir(), ran, ran)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(got.Problems, "\n")
}

func TestThePatternsOfCypressAreReadAsGlobbyReadsThemOrRefused(t *testing.T) {
	for _, name := range []string{"globby.json", "globby-emoji.json"} {
		t.Run(name, func(t *testing.T) { readAsGlobby(t, name) })
	}
}

func readAsGlobby(t *testing.T, name string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "cypress", name))
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Files []string
		Cases []struct {
			Include, Exclude, Selects, Alarm []string
			Refused                          string
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) == 0 {
		t.Fatalf("%d cases, %v", len(table.Cases), err)
	}
	dir := t.TempDir()
	for _, f := range table.Files {
		write(t, dir, map[string]string{f: ""})
	}
	in := func(patterns []string) []string {
		return strings.Split(strings.ReplaceAll(strings.Join(patterns, "\n"), "ROOT", filepath.ToSlash(dir)), "\n")
	}
	for _, c := range table.Cases {
		if runtime.GOOS == "windows" && strings.Contains(strings.Join(c.Include, ""), `\`) {
			continue
		}
		selected := slices.Sorted(slices.Values(slices.Concat(c.Selects, c.Alarm)))
		include, exclude, refused := in(c.Include), []string(nil), in([]string{c.Refused})[0]
		option, pattern := "specPattern", include[0]
		if len(c.Exclude) > 0 {
			exclude = in(c.Exclude)
			option, pattern = "excludeSpecPattern", exclude[0]
		}
		want := "the specPattern of Cypress selects " + strings.Join(selected, ", ") + ", and no glob of files does (fix: "
		if refused != "" {
			want = fmt.Sprintf("the %s of Cypress holds %q, and vtc cannot read %q in it as Cypress does (fix: write it ", option, pattern, refused)
		}
		got := patternProblems(t, dir, include, exclude)
		if (len(selected) == 0 && refused == "" && got != "") || ((len(selected) > 0 || refused != "") && !strings.Contains(got, want)) {
			t.Errorf("%q without %q: got %q, want %q", c.Include, c.Exclude, got, want)
		}
	}
}

func TestASpecThatRanOutsideThePatternAsVtcReadsItIsAProblem(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"cypress/e2e/a.cy.ts": ""})
	if got := patternProblems(t, dir, []string{"cypress/e2e/*.cy.js"}, nil, "cypress/e2e/a.cy.ts"); !strings.Contains(got, "Cypress ran cypress/e2e/a.cy.ts, and vtc reads its specPattern as one that leaves it out (fix: ") {
		t.Errorf("got %q", got)
	}
}

func TestAFolderWrittenInAnotherCaseIsFoundWhereTheDiskFindsIt(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"cypress/e2e/a.cy.ts": "", "cypress/e2e/b.CY.ts": "", "cypress/e2e/wip/c.cy.ts": ""})
	_, missing := os.Stat(filepath.Join(dir, "Cypress"))
	for exclude, selected := range map[string]string{
		"cypress/e2e/wip": "cypress/e2e/a.cy.ts, cypress/e2e/wip/c.cy.ts", "cypress/e2e/wip/**": "cypress/e2e/a.cy.ts, cypress/e2e/wip/c.cy.ts",
		"Cypress/e2e/wip": "cypress/e2e/a.cy.ts", "Cypress/e2e/wip/**": "cypress/e2e/a.cy.ts", "**/wip": "cypress/e2e/a.cy.ts",
	} {
		want := "the specPattern of Cypress selects " + selected + ", and no glob of files does"
		if missing != nil {
			want = ""
		}
		if got := patternProblems(t, dir, []string{"Cypress/e2e/**/*.cy.ts"}, []string{exclude}); (got == "") != (want == "") || !strings.Contains(got, want) {
			t.Errorf("without %s: got %q, want %q", exclude, got, want)
		}
	}
}
