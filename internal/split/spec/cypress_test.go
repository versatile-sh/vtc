package spec_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

const standIn = `const fs = require('fs')
exports.cli = { parseRunArguments: async (words) => ({ words }) }
exports.run = async (options) => {
  fs.writeFileSync('asked.json', JSON.stringify({ ...options, videos: process.env.CYPRESS_VIDEOS_FOLDER }))
  return JSON.parse(fs.readFileSync('recorded.json', 'utf8'))
}
`

type drivenRun struct {
	got    spec.Results
	code   int
	dir    string
	record string
}

func drive(t *testing.T, recording string, files, planned []string, more map[string]string, args ...string) drivenRun {
	t.Helper()
	o := parse(t, spec.Cypress, map[string][]string{"files": files, "args": args})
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
	write(t, run.dir, map[string]string{"node_modules/cypress/index.js": standIn, "recorded.json": strings.ReplaceAll(string(raw), "/home/runner/work/_temp/cy/cypress/", media)})
	write(t, run.dir, more)
	for _, p := range planned {
		write(t, run.dir, map[string]string{p: ""})
	}
	for _, p := range []string{"videos/pass.cy.js.mp4", "screenshots/pass.cy.js/total.png", "screenshots/fail.cy.js/fails on every attempt (failed) (attempt 2).png"} {
		write(t, run.record, map[string]string{"results-files/" + p: ""})
	}
	given, err := json.Marshal(append([]string{}, args...))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), node, append([]string{"-e", spec.CypressDriver, "--", results, string(given)}, planned...)...)
	cmd.Dir = run.dir
	cmd.Env = append(os.Environ(), "VTC_RESULTS="+filepath.Join(run.record, "results.json"))
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	run.code = cmd.ProcessState.ExitCode()
	run.got, err = o.Collect(run.dir, results, run.record, planned, planned)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return run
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
	run := drive(t, "green", []string{"cypress/e2e/*.cy.js"}, planned, nil, "--browser", "chrome")
	raw, err := os.ReadFile(filepath.Join(run.dir, "asked.json"))
	if err != nil {
		t.Fatal(err)
	}
	var asked struct {
		Words  []string
		Spec   string
		Videos string
	}
	if err := json.Unmarshal(raw, &asked); err != nil || !slices.Equal(asked.Words, []string{"cypress", "run", "--browser", "chrome"}) || asked.Spec != strings.Join(planned, ",") ||
		asked.Videos != filepath.Join(run.record, "results-files", "videos") {
		t.Errorf("got %+v, %v", asked, err)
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
