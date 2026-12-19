package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/playwright"
)

const fakeNpxEnv = "VTC_FAKE_NPX"

type staticList []byte

func (l staticList) Run(context.Context, string, string, ...string) ([]byte, error) { return l, nil }

type fakeSpec struct {
	Title  string     `json:"title"`
	File   string     `json:"file"`
	Line   int        `json:"line"`
	Column int        `json:"column"`
	Tests  []fakeTest `json:"tests"`
}

type fakeTest struct {
	ProjectName    string       `json:"projectName"`
	ExpectedStatus string       `json:"expectedStatus"`
	Status         string       `json:"status,omitempty"`
	Results        []fakeResult `json:"results"`
}

type fakeResult struct {
	Duration float64 `json:"duration"`
	Retry    int     `json:"retry"`
	Status   string  `json:"status"`
}

type fakeError struct {
	Message string `json:"message"`
}

type fakeNode struct {
	Title  string      `json:"title"`
	File   string      `json:"file,omitempty"`
	Specs  []fakeSpec  `json:"specs"`
	Suites []*fakeNode `json:"suites,omitempty"`
}

func fakeNpx(args []string) int {
	if path := os.Getenv("FAKE_NPX_LOG"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 2
		}
		fmt.Fprintln(f, strings.Join(args, " "))
		_ = f.Close()
	}
	switch {
	case slices.Contains(args, "merge-reports"):
		return fakeMerge(args[len(args)-1])
	case slices.Contains(args, "--version"):
		fmt.Println("Version 1.56.1")
		return 0
	case slices.Contains(args, "--list"):
		raw, err := os.ReadFile(os.Getenv("FAKE_LIST"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := fakeFocus(raw, args); err != nil {
			return 2
		}
		os.Stdout.Write(raw)
		return 0
	}
	if path := os.Getenv("FAKE_MENDS"); path != "" && os.WriteFile(path, []byte("export const h = 1\n"), 0o644) != nil {
		return 2
	}
	raw, err := os.ReadFile(os.Getenv("FAKE_LIST"))
	if err != nil {
		return 2
	}
	pw, _ := playwright.New(staticList(raw))
	listing, err := pw.List(context.Background(), "/x", nil)
	if err != nil {
		return 2
	}
	var picked []playwright.Test
	if i := slices.Index(args, "--test-list"); i >= 0 {
		body, err := os.ReadFile(args[i+1])
		if err != nil {
			return 2
		}
		rows := map[string]bool{}
		for _, row := range strings.Split(strings.TrimSpace(string(body)), "\n") {
			rows[row] = true
		}
		for _, t := range listing.Tests {
			title := strings.ReplaceAll(t.Title, "\n", " ")
			if rows[fmt.Sprintf("[%s] › %s:%d › %s", t.Project, t.File, t.Line, title)] {
				picked = append(picked, t)
			}
		}
	} else if i := slices.Index(args, "--shard"); i >= 0 {
		idx, count, _ := strings.Cut(args[i+1], "/")
		n, _ := strconv.Atoi(idx)
		c, _ := strconv.Atoi(count)
		for k, t := range listing.Tests {
			if k%c == n-1 {
				picked = append(picked, t)
			}
		}
	} else {
		picked = listing.Tests
	}
	if slices.ContainsFunc(picked, fakeMarked) {
		picked = slices.DeleteFunc(slices.Clone(picked), func(t playwright.Test) bool { return !fakeMarked(t) })
	}
	if drop := os.Getenv("FAKE_DROP"); drop != "" {
		picked = slices.DeleteFunc(slices.Clone(picked), func(t playwright.Test) bool { return strings.Contains(t.ID, drop) })
	}
	files := map[string]*fakeNode{}
	var order []string
	failed := 0
	for k, t := range picked {
		status, result := "expected", "passed"
		if fail := os.Getenv("FAKE_FAIL"); fail != "" && strings.Contains(t.ID, fail) {
			status, result, failed = "unexpected", "failed", failed+1
		}
		root := files[t.File]
		if root == nil {
			root = &fakeNode{Title: t.File, File: t.File}
			files[t.File] = root
			order = append(order, t.File)
		}
		parts := strings.Split(t.Title, playwright.Sep)
		cur := root
		for _, part := range parts[:len(parts)-1] {
			var next *fakeNode
			for _, s := range cur.Suites {
				if s.Title == part {
					next = s
				}
			}
			if next == nil {
				next = &fakeNode{Title: part}
				cur.Suites = append(cur.Suites, next)
			}
			cur = next
		}
		cur.Specs = append(cur.Specs, fakeSpec{Title: parts[len(parts)-1], File: t.File, Line: t.Line,
			Tests: []fakeTest{{ProjectName: t.Project, ExpectedStatus: "passed", Status: status, Results: []fakeResult{{Duration: float64(100 * (k + 1)), Status: result}}}}})
	}
	doc := struct {
		Suites []*fakeNode    `json:"suites"`
		Errors []fakeError    `json:"errors"`
		Stats  map[string]int `json:"stats"`
	}{Errors: []fakeError{}, Stats: map[string]int{"expected": len(picked), "skipped": 0, "unexpected": failed, "flaky": 0}}
	for _, f := range order {
		doc.Suites = append(doc.Suites, files[f])
	}
	exit, _ := strconv.Atoi(os.Getenv("FAKE_EXIT"))
	if failed > 0 {
		exit = 1
	}
	if text := os.Getenv("FAKE_ERROR"); text != "" {
		doc.Errors, exit = append(doc.Errors, fakeError{Message: text}), 1
	}
	if flag := os.Getenv("FAKE_NO_REPORT"); flag != "" {
		if _, err := os.Stat(flag); err == nil {
			return 0
		}
	}
	out, _ := json.Marshal(doc)
	if err := os.WriteFile(os.Getenv("PLAYWRIGHT_JSON_OUTPUT_FILE"), out, 0o644); err != nil {
		return 2
	}
	if blob := os.Getenv("PLAYWRIGHT_BLOB_OUTPUT_FILE"); blob != "" && strings.Contains(strings.Join(args, " "), ",blob") {
		if lost := os.Getenv("FAKE_LOST_BLOB"); lost == "" || !strings.Contains(blob, lost) {
			if err := os.WriteFile(blob, []byte("a blob"), 0o644); err != nil {
				return 2
			}
		}
	}
	if path := os.Getenv("PLAYWRIGHT_JUNIT_OUTPUT_FILE"); path != "" {
		var b strings.Builder
		b.WriteString(`<testsuites id="" name="" tests="` + strconv.Itoa(len(picked)) + `" failures="0" skipped="0" errors="0" time="1">`)
		for _, t := range picked {
			b.WriteString(`<testsuite name="` + t.File + `" timestamp="2026-12-08T00:00:00.000Z" hostname="` + t.Project + `" tests="1" failures="0" skipped="0" time="0.1" errors="0">`)
			b.WriteString(`<testcase name="` + strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;").Replace(t.Title) + `" classname="` + t.File + `" time="0.1"></testcase></testsuite>`)
		}
		b.WriteString(`</testsuites>`)
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			return 2
		}
	}
	return exit
}

func fakeMerge(folder string) int {
	blobs, err := filepath.Glob(filepath.Join(folder, "*.zip"))
	if err != nil || os.Getenv("FAKE_MERGE_FAILS") != "" {
		return 1
	}
	var reports []struct{ Path string }
	if json.Unmarshal([]byte(os.Getenv("FAKE_REPORTS")), &reports) != nil {
		return 2
	}
	for _, r := range reports {
		if os.MkdirAll(filepath.Dir(r.Path), 0o755) != nil || os.WriteFile(r.Path, fmt.Appendf(nil, "whole, of %d blobs", len(blobs)), 0o644) != nil {
			return 2
		}
	}
	return 0
}

func fakeMarked(t playwright.Test) bool {
	only := os.Getenv("FAKE_ONLY")
	return only != "" && strings.Contains(t.ID, only)
}

func fakeFocus(raw []byte, args []string) error {
	at := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "--reporter=json,") })
	reports := os.Getenv("FAKE_REPORTS")
	if at < 0 || os.Getenv("FAKE_ONLY")+reports == "" {
		return nil
	}
	pw, err := playwright.New(staticList(raw))
	if err != nil {
		return err
	}
	listing, err := pw.List(context.Background(), "/x", nil)
	if err != nil {
		return err
	}
	focus := map[string][]map[string]string{}
	for k, t := range listing.Tests {
		only := ""
		if fakeMarked(t) {
			only = fmt.Sprintf("%s:%d", t.File, t.Line)
		}
		focus[t.ID] = []map[string]string{{"node": "/0"}, {"node": fmt.Sprintf("/0/%d", k), "only": only}}
	}
	told := map[string]any{}
	if os.Getenv("FAKE_ONLY") != "" {
		told["focus"] = focus
	}
	if names := os.Getenv("FAKE_REPORTERS"); names != "" {
		told["reporters"] = strings.Split(names, ",")
	}
	if reports != "" {
		told["reports"] = json.RawMessage(reports)
	}
	doc, err := json.Marshal(told)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(filepath.Dir(strings.TrimPrefix(args[at], "--reporter=json,")), "facts.json"), doc, 0o600)
}

const playwrightProject = `version: 1
gates:
  check:
    steps:
      - id: e2e
        run: npx playwright test --project alpha --project beta
        split: {by: playwright, shards: 3, args: ["--project", "alpha", "--project", "beta"]}
`

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func playwrightEnv(t *testing.T, extra ...string) app.Env {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vtc.yml"), []byte(playwrightProject), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, ".vtc/\n")
	bin := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexport " + fakeNpxEnv + "=1\nexec " + shQuote(self) + ` "$@"` + "\n"
	if err := os.WriteFile(filepath.Join(bin, "npx"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeNpxCmd(bin, self); err != nil {
		t.Fatal(err)
	}
	list, err := filepath.Abs(filepath.Join("..", "internal", "split", "playwright", "testdata", "list-serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	extra = append([]string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "FAKE_LIST=" + list}, extra...)
	return newEnv(t, dir, extra...)
}

func TestAPlaywrightStepRunsUnsplitFirstThenBalancedByItsRecordedTimes(t *testing.T) {
	env := playwrightEnv(t)
	first := cli(t, env, "plan")
	if first.code != app.ExitOK || !strings.Contains(first.stdout, "split e2e by playwright: 3 shards") || !strings.Contains(first.stdout, "no timings recorded") {
		t.Fatalf("first plan: %d\n%s%s", first.code, first.stdout, first.stderr)
	}
	run := cli(t, env, "run")
	if run.code != app.ExitOK || !strings.Contains(run.stdout, "times    e2e  20 units recorded in .vtc/times/e2e.json") {
		t.Fatalf("first run: %d\n%s%s", run.code, run.stdout, run.stderr)
	}
	second := cli(t, env, "plan")
	if second.code != app.ExitOK || strings.Contains(second.stdout, "no timings recorded") || !strings.Contains(second.stdout, "partitioned by") {
		t.Fatalf("second plan: %d\n%s", second.code, second.stdout)
	}
	if v := cli(t, env, "verify"); v.code != app.ExitOK || !strings.Contains(v.stdout, "ok    e2e: 3 shards by playwright cover every unit exactly once") {
		t.Fatalf("verify: %d\n%s%s", v.code, v.stdout, v.stderr)
	}
	again := cli(t, env, "run")
	if again.code != app.ExitOK {
		t.Fatalf("balanced run: %d\n%s%s", again.code, again.stdout, again.stderr)
	}
	rep := runReport(t, cli(t, env, "run", "--json"))
	if len(rep.Steps) != 3 || rep.Steps[0].SplitOf != "e2e" {
		t.Fatalf("steps %+v", rep.Steps)
	}
	log, err := os.ReadFile(filepath.Join(rep.Dir, rep.Steps[0].Log))
	if err != nil || !strings.Contains(string(log), "PASSED ") {
		t.Fatalf("shard log %q %v", log, err)
	}
	serial := cli(t, env, "run", "--serial")
	if serial.code != app.ExitOK {
		t.Fatalf("serial: %d\n%s%s", serial.code, serial.stdout, serial.stderr)
	}
}

func TestASplitPlaywrightRunComparesSameWithTheSerialRunTestByTest(t *testing.T) {
	env := playwrightEnv(t)
	if r := cli(t, env, "run"); r.code != app.ExitOK {
		t.Fatalf("seed run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	serial := cli(t, env, "run", "--serial", "--json")
	if serial.code != app.ExitOK {
		t.Fatalf("serial: %d\n%s%s", serial.code, serial.stdout, serial.stderr)
	}
	split := cli(t, env, "run", "--json")
	if split.code != app.ExitOK {
		t.Fatalf("split: %d\n%s%s", split.code, split.stdout, split.stderr)
	}
	par := runReport(t, split)
	if len(par.Steps) != 3 || par.Steps[0].SplitOf != "e2e" {
		t.Fatalf("split steps %+v", par.Steps)
	}
	cmp := cli(t, env, "compare", runReport(t, serial).Name, par.Name)
	if cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "20 tests agree") {
		t.Fatalf("compare: %d\n%s%s", cmp.code, cmp.stdout, cmp.stderr)
	}
	lossy := env
	lossy.Environ = append(slices.Clone(env.Environ), "FAKE_DROP=pays [card]")
	lossy.Registry = app.DefaultRegistry(lossy.Environ)
	short := cli(t, lossy, "run", "--serial", "--json")
	if short.code != app.ExitOK {
		t.Fatalf("serial run that loses a test: %d\n%s%s", short.code, short.stdout, short.stderr)
	}
	diff := cli(t, env, "compare", runReport(t, short).Name, par.Name)
	lost := []string{"DIFF  e2e: only in " + par.Name + ": ", "alpha › serial.spec.ts:5 › checkout flow › pays [card]", "beta › serial.spec.ts:5 › checkout flow › pays [card]"}
	if diff.code != app.ExitFail || slices.ContainsFunc(lost, func(s string) bool { return !strings.Contains(diff.stdout, s) }) {
		t.Fatalf("compare with a lost test: %d\n%s%s", diff.code, diff.stdout, diff.stderr)
	}
}

func TestShardsOfOneCheckoutDoNotClearTheOutputOfEachOther(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := playwrightEnv(t, "FAKE_NPX_LOG="+log)
	raw, err := os.ReadFile(filepath.Join("..", "internal", "split", "playwright", "testdata", "list-serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	output, err := json.Marshal(filepath.Join(env.Dir, "test-results"))
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(t.TempDir(), "list.json")
	old := filepath.Join(env.Dir, "test-results", "old", "trace.zip")
	for path, body := range map[string]string{list: strings.ReplaceAll(string(raw), `"/repo/test-results"`, string(output)), old: "of an earlier run"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r := cli(t, withEnv(env, "FAKE_LIST="+list), "plan"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("a plan that runs nothing cleared the output folder: %v", err)
	}
	if r := cli(t, withEnv(env, "FAKE_LIST="+list), "run"); r.code != app.ExitOK {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("what an earlier run left is still there: %v", err)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if want := fmt.Sprintf("--output=test-results/shard-%d", i); strings.Count(string(calls), want) != 1 {
			t.Errorf("%s is not in one command:\n%s", want, calls)
		}
	}
}

func TestAShardThatLosesATestFailsTheCompletenessCheck(t *testing.T) {
	env := playwrightEnv(t)
	if r := cli(t, env, "run"); r.code != app.ExitOK {
		t.Fatalf("seed run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	lossy := playwrightEnv(t, "FAKE_DROP=pays [card]")
	if err := os.CopyFS(filepath.Join(lossy.Dir, ".vtc"), os.DirFS(filepath.Join(env.Dir, ".vtc"))); err != nil {
		t.Fatal(err)
	}
	r := cli(t, lossy, "run")
	if r.code != app.ExitFail || !strings.Contains(r.stdout+r.stderr, "missing") {
		t.Fatalf("lossy run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func shardDirs(env app.Env, n int) []string {
	var out []string
	for i := range n {
		out = append(out, filepath.Join(env.Dir, ".vtc", "playwright", strconv.Itoa(i)))
	}
	return out
}

func TestPlaywrightCIFlowPlansRunsShardsChecksAndMerges(t *testing.T) {
	env := playwrightEnv(t)
	plan := cli(t, env, "playwright", "plan", "e2e", "--shards", "3")
	if plan.code != app.ExitOK || !strings.Contains(plan.stdout, "20 tests in 3 shards by shard") || !strings.Contains(plan.stdout, "no timings recorded yet") {
		t.Fatalf("first plan: %d\n%s%s", plan.code, plan.stdout, plan.stderr)
	}
	for i := range 3 {
		r := cli(t, env, "playwright", "test", "--shard", strconv.Itoa(i))
		if r.code != app.ExitOK || !strings.Contains(r.stdout, "shard "+strconv.Itoa(i)+" of 3: PASS") {
			t.Fatalf("shard %d: %d\n%s%s", i, r.code, r.stdout, r.stderr)
		}
	}
	merged := filepath.Join(env.Dir, ".vtc", "playwright-times.json")
	if r := cli(t, env, append([]string{"playwright", "times", "merge", "--out", merged}, shardDirs(env, 3)...)...); r.code != app.ExitOK || !strings.Contains(r.stdout, "20 tests merged") {
		t.Fatalf("merge: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	planFile := filepath.Join(env.Dir, ".vtc", "playwright-plan.json")
	junit, summary := filepath.Join(env.Dir, "junit.xml"), filepath.Join(env.Dir, "summary.md")
	check := cli(t, env, append([]string{"playwright", "check", planFile, "--junit", junit, "--summary", summary}, shardDirs(env, 3)...)...)
	if check.code != app.ExitOK || !strings.Contains(check.stdout, "ok       every one of the 20 tests ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	md, err := os.ReadFile(summary)
	if err != nil || !strings.Contains(string(md), "### Playwright: PASS") || !strings.Contains(string(md), "20 tests: 20 passed") {
		t.Fatalf("summary %q %v", md, err)
	}
	xml, err := os.ReadFile(junit)
	if err != nil || !strings.Contains(string(xml), `tests="20"`) {
		t.Fatalf("junit %q %v", xml, err)
	}
	second := cli(t, env, "playwright", "plan", "e2e", "--shards", "3")
	if second.code != app.ExitOK || !strings.Contains(second.stdout, "by test-list (") || !strings.Contains(second.stdout, "20 tests timed in .vtc/playwright-times.json") {
		t.Fatalf("second plan: %d\n%s%s", second.code, second.stdout, second.stderr)
	}
	for i := range 3 {
		if r := cli(t, env, "playwright", "test", "--shard", strconv.Itoa(i)); r.code != app.ExitOK {
			t.Fatalf("balanced shard %d: %d\n%s%s", i, r.code, r.stdout, r.stderr)
		}
	}
	if r := cli(t, env, append([]string{"playwright", "check", planFile}, shardDirs(env, 3)...)...); r.code != app.ExitOK {
		t.Fatalf("balanced check: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	partial := cli(t, env, append([]string{"playwright", "check", planFile}, shardDirs(env, 2)...)...)
	if partial.code != app.ExitFail || !strings.Contains(partial.stdout, "shard 2 has no record") {
		t.Fatalf("missing record: %d\n%s%s", partial.code, partial.stdout, partial.stderr)
	}
}

func TestPlaywrightShardRefusesAPlanThatAddedTestsOutdated(t *testing.T) {
	env := playwrightEnv(t)
	if r := cli(t, env, "playwright", "plan", "e2e", "--shards", "2"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	raw, err := os.ReadFile(filepath.Join("..", "internal", "split", "playwright", "testdata", "list-serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	suites, _ := doc["suites"].([]any)
	doc["suites"] = append(suites, map[string]any{"title": "new.spec.ts", "file": "new.spec.ts", "specs": []any{map[string]any{
		"title": "added after planning", "file": "new.spec.ts", "line": 3, "column": 5, "tests": []any{map[string]any{"projectName": "alpha", "results": []any{}}}}}})
	changed, _ := json.Marshal(doc)
	list := filepath.Join(t.TempDir(), "list.json")
	if err := os.WriteFile(list, changed, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.Dir, "new.spec.ts"), []byte("test('added after planning')"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := env
	later.Environ = append(slices.Clone(env.Environ), "FAKE_LIST="+list)
	later.Registry = app.DefaultRegistry(later.Environ)
	r := cli(t, later, "playwright", "test", "--shard", "0")
	if r.code == app.ExitOK || !strings.Contains(r.stderr, "1 added (first: alpha › new.spec.ts:3 › added after planning)") || !strings.Contains(r.stdout, "the tree changed since the plan") {
		t.Fatalf("added test: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestARecordOfAnEarlierPlanDoesNotStandForAShardThatNeverRan(t *testing.T) {
	env := playwrightEnv(t)
	for range 2 {
		if r := cli(t, env, "playwright", "plan", "e2e", "--shards", "2"); r.code != app.ExitOK {
			t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
		}
		if r := cli(t, env, "playwright", "test", "--shard", "0"); r.code != app.ExitOK {
			t.Fatalf("shard 0: %d\n%s%s", r.code, r.stdout, r.stderr)
		}
		if _, err := os.Stat(filepath.Join(env.Dir, ".vtc", "playwright", "1", "record.json")); err != nil {
			if r := cli(t, env, "playwright", "test", "--shard", "1"); r.code != app.ExitOK {
				t.Fatalf("shard 1: %d\n%s%s", r.code, r.stdout, r.stderr)
			}
		}
	}
	check := cli(t, env, append([]string{"playwright", "check", filepath.Join(env.Dir, ".vtc", "playwright-plan.json")}, shardDirs(env, 2)...)...)
	if check.code == app.ExitOK || !strings.Contains(check.stderr, "ran another plan") {
		t.Fatalf("shard 1 of the second plan never ran: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}

func TestPlaywrightShardRefusesAPlanOfAnEnvironmentThatListsOtherTests(t *testing.T) {
	env := playwrightEnv(t)
	if r := cli(t, env, "playwright", "plan", "e2e", "--shards", "2"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, withEnv(env, "STAGING=1"), "playwright", "test", "--shard", "0"); r.code != app.ExitOK {
		t.Fatalf("the same tests under another variable: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	raw, err := os.ReadFile(filepath.Join("..", "internal", "split", "playwright", "testdata", "list-serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(t.TempDir(), "list.json")
	if err := os.WriteFile(list, bytes.Replace(raw, []byte("pays [card]"), []byte("pays [card] on staging"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	r := cli(t, withEnv(env, "FAKE_LIST="+list), "playwright", "test", "--shard", "0")
	if r.code == app.ExitOK || !strings.Contains(r.stderr, "list other tests than the plan") {
		t.Fatalf("a test only this environment makes never runs, and the shard says ok: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestPlaywrightShardListsTheSuiteItselfAndThenRunsOnce(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := playwrightEnv(t, "FAKE_NPX_LOG="+log)
	pkg := filepath.Join(env.Dir, "node_modules", "@playwright", "test")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"version":"1.56.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := cli(t, env, "playwright", "plan", "e2e", "--shards", "2"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	planned, err := os.ReadFile(log)
	if err != nil || strings.Count(string(planned), "\n") != 1 || !strings.Contains(string(planned), "--list") {
		t.Fatalf("plan npx calls %q %v, want one listing", planned, err)
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if r := cli(t, env, "playwright", "test", "--shard", "0"); r.code != app.ExitOK {
		t.Fatalf("shard: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	ran, err := os.ReadFile(log)
	if err != nil || strings.Count(string(ran), "\n") != 2 || strings.Count(string(ran), "--list") != 1 || strings.Contains(string(ran), "--version") {
		t.Fatalf("shard npx calls %q %v, want one listing and the run", ran, err)
	}
}

func playwrightSelectEnv(t *testing.T) app.Env {
	t.Helper()
	env := playwrightEnv(t)
	yml := strings.Replace(playwrightProject, "        split:", "        select: playwright\n        split:", 1)
	if err := os.WriteFile(filepath.Join(env.Dir, "vtc.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, env.Dir, "add", ".")
	git(t, env.Dir, "commit", "-q", "-m", "select")
	env.Environ = append(env.Environ, "CI=")
	return env
}

func TestPlaywrightPlanIsChangedByDefaultOnAStepWithASelectorAndAllPlansEverything(t *testing.T) {
	env := playwrightSelectEnv(t)
	changed := cli(t, env, "playwright", "plan", "e2e", "--shards", "2")
	if changed.code != app.ExitOK || strings.Contains(changed.stdout, "scope    all") || !strings.Contains(changed.stdout, "changed  ") {
		t.Fatalf("default plan: %d\n%s%s", changed.code, changed.stdout, changed.stderr)
	}
	all := cli(t, env, "playwright", "plan", "e2e", "--shards", "2", "--all")
	if all.code != app.ExitOK || !strings.Contains(all.stdout, "scope    all: --all") || strings.Contains(all.stdout, "changed  ") || !strings.Contains(all.stdout, "20 tests") {
		t.Fatalf("--all plan: %d\n%s%s", all.code, all.stdout, all.stderr)
	}
	both := cli(t, env, "playwright", "plan", "e2e", "--shards", "2", "--all", "--since", "HEAD")
	if both.code != app.ExitUsage || !strings.Contains(both.stderr, "--all") {
		t.Fatalf("--all with --since: %d\n%s", both.code, both.stderr)
	}
}

func TestPlaywrightPlanRunsEverythingAndSaysWhyWithoutASelectorOrOnAScheduledRun(t *testing.T) {
	plain := cli(t, playwrightEnv(t), "playwright", "plan", "e2e", "--shards", "2")
	if plain.code != app.ExitOK || !strings.Contains(plain.stdout, "scope    all: the step has no select: playwright") || !strings.Contains(plain.stdout, "20 tests") {
		t.Fatalf("no selector: %d\n%s%s", plain.code, plain.stdout, plain.stderr)
	}
	env := playwrightSelectEnv(t)
	env.Environ = append(env.Environ, "GITHUB_EVENT_NAME=schedule")
	scheduled := cli(t, env, "playwright", "plan", "e2e", "--shards", "2")
	if scheduled.code != app.ExitOK || !strings.Contains(scheduled.stdout, "scope    all: a scheduled run") || !strings.Contains(scheduled.stdout, "20 tests") {
		t.Fatalf("scheduled: %d\n%s%s", scheduled.code, scheduled.stdout, scheduled.stderr)
	}
}
