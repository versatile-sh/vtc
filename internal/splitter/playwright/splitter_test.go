package playwright_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/balance"
	pw "github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/port"
)

type fake struct {
	list    []byte
	version string
}

func (f fake) Run(_ context.Context, _, _ string, args ...string) ([]byte, error) {
	switch {
	case slices.Contains(args, "--version"):
		return []byte(f.version), nil
	case slices.Contains(args, "--list"):
		return f.list, nil
	}
	return nil, errors.New("unexpected")
}

func listing(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "split", "playwright", "testdata", "list-serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func step(shards int, opts map[string][]string) port.Step {
	run := "npx playwright test"
	if a := opts["args"]; len(a) > 0 {
		run += " " + strings.Join(a, " ")
	}
	return port.Step{ID: "e2e", Run: []string{run}, Split: &port.Split{By: playwright.Name, Shards: shards, Options: opts}}
}

func requestOf(t *testing.T, s port.Step, times map[string]time.Duration) (playwright.Splitter, port.SplitRequest) {
	t.Helper()
	return playwright.Splitter{Runner: fake{list: listing(t), version: "Version 1.56.1"}}, port.SplitRequest{Step: s, Root: "/repo", Times: times, Fallback: 2}
}

func allTimes(t *testing.T) map[string]time.Duration {
	t.Helper()
	l, err := pw.New(fake{list: listing(t)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := l.List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]time.Duration{}
	for _, test := range got.Tests {
		out[test.ID] = time.Second
	}
	return out
}

func TestWholeNeedsARunThatMatchesTheOptions(t *testing.T) {
	sp := playwright.Splitter{}
	run, err := sp.Whole(step(2, map[string][]string{"args": {"--project", "alpha"}}))
	if err != nil {
		t.Fatal(err)
	}
	want := `PLAYWRIGHT_JSON_OUTPUT_FILE="$VTC_RESULTS" npx playwright test --reporter=json,line --project alpha`
	if len(run) != 1 || run[0] != want {
		t.Fatalf("whole %q", run)
	}
	bad := step(2, map[string][]string{"args": {"--project", "alpha"}})
	bad.Run = []string{"npx playwright test"}
	if _, err := sp.Whole(bad); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "set run: npx playwright test --project alpha") {
		t.Fatalf("mismatch: %v", err)
	}
	for _, opt := range []map[string][]string{{"args": {"--shard=1/2"}}, {"nope": {"x"}}, {"overhead-file": {"fast"}}, {"level": {"a", "b"}}} {
		if _, err := sp.Whole(step(2, opt)); !errors.Is(err, port.ErrInvalid) {
			t.Fatalf("%v accepted: %v", opt, err)
		}
	}
	if _, err := sp.Whole(port.Step{ID: "x", Run: []string{"npx playwright test"}}); !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("not a split step: %v", err)
	}
}

func TestPlanBalancesByRecordedTimeAndEveryShardRunsItsListThroughTheShell(t *testing.T) {
	sp, req := requestOf(t, step(3, nil), allTimes(t))
	plan, err := sp.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Shards) != 3 || !plan.Balanced || len(plan.Units.All) != 20 || plan.Whole {
		t.Fatalf("plan %+v", plan)
	}
	var covered []string
	bin := t.TempDir()
	fakeNpx := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in --test-list) cp \"$2\" \"$OUT\"; shift;; esac; shift; done\nprintf '{\"suites\":[]}' > \"$PLAYWRIGHT_JSON_OUTPUT_FILE\"\nexit 3\n"
	if err := os.WriteFile(filepath.Join(bin, "npx"), []byte(fakeNpx), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, sh := range plan.Shards {
		out := filepath.Join(t.TempDir(), "list.txt")
		results := filepath.Join(t.TempDir(), "r.json")
		cmd := exec.Command("sh", "-c", sh.Run[0])
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "OUT="+filepath.ToSlash(out), "VTC_RESULTS="+filepath.ToSlash(results))
		err := cmd.Run()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 3 {
			t.Fatalf("shard %d: the exit status of npx must be the shard's: %v", i+1, err)
		}
		body, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		rows := strings.Split(strings.TrimSpace(string(body)), "\n")
		if len(rows) != len(sh.Units) {
			t.Fatalf("shard %d list has %d rows for %d units", i+1, len(rows), len(sh.Units))
		}
		for _, row := range rows {
			if !strings.HasPrefix(row, "[alpha] › ") && !strings.HasPrefix(row, "[beta] › ") {
				t.Fatalf("row %q", row)
			}
			covered = append(covered, row)
		}
	}
	if !slices.ContainsFunc(covered, func(r string) bool { return strings.HasSuffix(r, `checkout flow › pays [card] "now"`) }) {
		t.Fatalf("the title with brackets and quotes was mangled by the shell: %q", covered)
	}
}

func TestAnEmptyShardWritesAnEmptyReportWithoutRunningPlaywright(t *testing.T) {
	sp, req := requestOf(t, step(40, nil), allTimes(t))
	plan, err := sp.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	var empty *port.Shard
	for i := range plan.Shards {
		if len(plan.Shards[i].Units) == 0 {
			empty = &plan.Shards[i]
		}
	}
	if empty == nil {
		t.Fatal("no empty shard")
	}
	results := filepath.Join(t.TempDir(), "r.json")
	cmd := exec.Command("sh", "-c", empty.Run[0])
	cmd.Env = append(os.Environ(), "PATH=/nonexistent", "VTC_RESULTS="+results)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	got, err := playwright.Splitter{}.Read(mustOpen(t, results), nil)
	if err != nil || len(got.Tests) != 0 {
		t.Fatalf("%v %+v", err, got)
	}
}

func mustOpen(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestPlanWithNoRecordedTimeLeavesTheSplitToPlaywrightAndSaysSo(t *testing.T) {
	sp, req := requestOf(t, step(0, nil), nil)
	req.Fallback = 4
	plan, err := sp.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Balanced || len(plan.Shards) != 4 || !strings.Contains(plan.Note, "no timings recorded") {
		t.Fatalf("plan %+v", plan)
	}
	if !strings.Contains(plan.Shards[1].Run[0], "--shard 2/4") {
		t.Fatalf("run %q", plan.Shards[1].Run[0])
	}
}

func TestPlanDerivesTheShardCountFromTheTarget(t *testing.T) {
	s := step(0, nil)
	s.Split.Target = 5 * time.Second
	sp, req := requestOf(t, s, allTimes(t))
	plan, err := sp.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Shards) < 4 || len(plan.Shards) > 20 {
		t.Fatalf("shards %d for 20s+ of tests at a 5s target", len(plan.Shards))
	}
}

func TestPlanUsesGrepWhenPlaywrightIsOlder(t *testing.T) {
	older := bytes.Replace(listing(t), []byte(`"version": "1.56.1"`), []byte(`"version": "1.49.1"`), 1)
	sp := playwright.Splitter{Runner: fake{list: older, version: "Version 1.56.1"}}
	plan, err := sp.Plan(t.Context(), port.SplitRequest{Step: step(2, nil), Root: "/repo", Times: allTimes(t)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.Note, "--grep") || !strings.Contains(plan.Shards[0].Run[0], "--grep") || strings.Contains(plan.Shards[0].Run[0], "--test-list") {
		t.Fatalf("plan %+v", plan)
	}
}

func TestVerifyAcceptsAPlanThatCoversEveryTestOnce(t *testing.T) {
	sp, req := requestOf(t, step(3, map[string][]string{"shared": {"alpha"}}), allTimes(t))
	plan, err := sp.Verify(t.Context(), req)
	if err != nil || len(plan.Shards) != 3 {
		t.Fatalf("%v %+v", err, plan)
	}
}

func shardResults(t *testing.T, plan port.SplitPlan, mutate func(i int, names []string) []string) []port.ShardResults {
	t.Helper()
	out := make([]port.ShardResults, len(plan.Shards))
	for i, sh := range plan.Shards {
		for _, name := range mutate(i, slices.Clone(sh.Units)) {
			out[i].Tests = append(out[i].Tests, port.TestResult{Name: name, Result: "passed"})
		}
	}
	return out
}

func TestCheckRequiresEveryTestExactlyOnce(t *testing.T) {
	sp, req := requestOf(t, step(2, nil), allTimes(t))
	plan, err := sp.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Units = plan.Units
	same := func(_ int, n []string) []string { return n }
	if err := sp.Check(t.Context(), req, shardResults(t, plan, same)); err != nil {
		t.Fatal(err)
	}
	lost := shardResults(t, plan, func(i int, n []string) []string {
		if i == 0 {
			return n[1:]
		}
		return n
	})
	if err := sp.Check(t.Context(), req, lost); !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "missing ") {
		t.Fatalf("lost: %v", err)
	}
	twice := shardResults(t, plan, func(i int, n []string) []string {
		if i == 1 {
			return append(n, plan.Shards[0].Units[0])
		}
		return n
	})
	if err := sp.Check(t.Context(), req, twice); !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "doubled ") {
		t.Fatalf("doubled: %v", err)
	}
	added := shardResults(t, plan, func(i int, n []string) []string {
		if i == 0 {
			return append(n, "alpha › new.spec.ts:2 › added after planning")
		}
		return n
	})
	if err := sp.Check(t.Context(), req, added); !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "unexpected ") {
		t.Fatalf("added: %v", err)
	}
}

func TestReadKeepsTheFinalAttemptTimeLabelsFlakyTestsAndLogsFailures(t *testing.T) {
	report := `{"suites":[{"title":"a.spec.ts","file":"a.spec.ts","specs":[
	  {"title":"flaky","file":"a.spec.ts","line":2,"tests":[{"projectName":"p","expectedStatus":"passed","results":[{"duration":3,"retry":0,"status":"failed","errors":[{"message":"boom"}]},{"duration":8,"retry":1,"status":"passed"}]}]},
	  {"title":"broken","file":"a.spec.ts","line":3,"tests":[{"projectName":"p","expectedStatus":"passed","results":[{"duration":5,"retry":0,"status":"failed","errors":[{"message":"expected 1"}]}]}]},
	  {"title":"later","file":"a.spec.ts","line":4,"tests":[{"projectName":"p","expectedStatus":"passed","results":[{"duration":0,"retry":0,"status":"skipped"}]}]}]}]}`
	var log bytes.Buffer
	got, err := playwright.Splitter{}.Read(strings.NewReader(report), &log)
	if err != nil {
		t.Fatal(err)
	}
	if got.Times["p › a.spec.ts:2 › flaky"] != 8*time.Millisecond || len(got.Times) != 2 {
		t.Fatalf("times %v: a test that did not run has no time", got.Times)
	}
	results := map[string]string{}
	for _, r := range got.Tests {
		results[r.Name] = r.Result
		if r.Package != "a.spec.ts" {
			t.Fatalf("package %q", r.Package)
		}
	}
	if results["p › a.spec.ts:2 › flaky"] != "flaky" || results["p › a.spec.ts:3 › broken"] != "failed" || results["p › a.spec.ts:4 › later"] != "did-not-run" {
		t.Fatalf("results %v", results)
	}
	if !strings.Contains(log.String(), "FAILED p › a.spec.ts:3 › broken") || !strings.Contains(log.String(), "expected 1") {
		t.Fatalf("log %q", log.String())
	}
}

func TestTheUnsplitRunRefusesToDropAReporterOfTheConfig(t *testing.T) {
	for name, c := range map[string]struct {
		installed, reporters string
		refused              bool
	}{
		"a gate before 1.63":       {"1.62.1", `["html", "./gate.ts"]`, true},
		"unreadable before 1.63":   {"1.62.1", "null", true},
		"html before 1.63":         {"1.62.1", `["html"]`, false},
		"a gate that 1.63 can add": {"1.63.0", `["./gate.ts"]`, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			pkg := filepath.Join(root, "node_modules", "@playwright", "test")
			if err := os.MkdirAll(pkg, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"version":"`+c.installed+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			sp := playwright.Splitter{Runner: telling{fake: fake{list: bytes.ReplaceAll(listing(t), []byte(`"version": "1.56.1"`), []byte(`"version": "`+c.installed+`"`))}, reporters: c.reporters}}
			err := sp.Keeps(t.Context(), port.SplitRequest{Step: step(2, nil), Root: root})
			if refused := errors.Is(err, port.ErrInvalid); refused != c.refused {
				t.Fatalf("err %v, want refused %v", err, c.refused)
			}
		})
	}
}

type telling struct {
	fake
	reporters string
}

func (f telling) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	for _, a := range args {
		if script, ok := strings.CutPrefix(a, "--reporter=json,"); ok {
			facts := `{"projects": [{"name": "alpha"}, {"name": "beta"}], "reporters": ` + f.reporters + `}`
			if err := os.WriteFile(filepath.Join(filepath.Dir(script), "facts.json"), []byte(facts), 0o600); err != nil {
				return nil, err
			}
		}
	}
	return f.fake.Run(ctx, dir, name, args...)
}

func TestCheckTakesASetupThatRanOnlyInTheShardsOfPlaywrightThatNeedIt(t *testing.T) {
	for name, c := range map[string]struct {
		times map[string]time.Duration
		setup [2]int
		ok    bool
	}{
		"its own shards, one needs the setup":        {setup: [2]int{1, 0}, ok: true},
		"its own shards, both need it":               {setup: [2]int{1, 1}, ok: true},
		"its own shards, the setup never ran":        {setup: [2]int{0, 0}},
		"its own shards, twice in one":               {setup: [2]int{3, 0}},
		"a test list that names it, lost in a shard": {times: allTimes(t), setup: [2]int{1, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			sp, req := requestOf(t, step(2, map[string][]string{"shared": {"beta"}}), c.times)
			plan, err := sp.Plan(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			req.Units = plan.Units
			ran := make([]port.ShardResults, 2)
			free := 0
			for _, id := range plan.Units.All {
				if strings.HasPrefix(id, "alpha") {
					ran[free%2].Tests = append(ran[free%2].Tests, port.TestResult{Name: id, Result: "passed"})
					free++
					continue
				}
				for shard, n := range c.setup {
					for range n {
						ran[shard].Tests = append(ran[shard].Tests, port.TestResult{Name: id, Result: "passed"})
					}
				}
			}
			if err := sp.Check(t.Context(), req, ran); (err == nil) != c.ok || (err != nil && !errors.Is(err, balance.ErrIncomplete)) {
				t.Fatalf("check says %v, want ok %v", err, c.ok)
			}
		})
	}
}

func TestEachShardWritesToAnOutputFolderOfItsOwn(t *testing.T) {
	for name, times := range map[string]map[string]time.Duration{"test lists": allTimes(t), "Playwright's own shards": nil} {
		sp, req := requestOf(t, step(2, nil), times)
		plan, err := sp.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		for i, s := range plan.Shards {
			if want := fmt.Sprintf(" --output=test-results/shard-%d", i+1); !strings.Contains(s.Run[0], want) {
				t.Errorf("%s: shard %d runs %s, want%s", name, i+1, s.Run[0], want)
			}
		}
		if !slices.Equal(plan.Clear, []string{filepath.FromSlash("/repo/test-results")}) {
			t.Errorf("%s: clears %q, want the folder Playwright clears", name, plan.Clear)
		}
		sp, req = requestOf(t, step(1, nil), times)
		one, err := sp.Plan(t.Context(), req)
		if err != nil || strings.Contains(one.Shards[0].Run[0], "--output") || len(one.Clear) > 0 {
			t.Errorf("%s: one shard runs %v and clears %q, %v; want the folder of a plain run", name, one.Shards, one.Clear, err)
		}
	}
}
