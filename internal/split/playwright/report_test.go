package playwright_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/balance"
	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func plannedTwo(t *testing.T) (playwright.Plan, playwright.Listing) {
	t.Helper()
	l := serialListing(t)
	p, err := playwright.Build(buildInput(l, timesAll(l, time.Second), 2))
	if err != nil {
		t.Fatal(err)
	}
	return p, l
}

func TestCheckAcceptsEveryTestRunningOnce(t *testing.T) {
	p, _ := plannedTwo(t)
	if err := p.Check(reportsOf(t, p, nil)); err != nil {
		t.Fatal(err)
	}
}

func TestCheckCountsARetriedTestOnceAndLabelsItFlaky(t *testing.T) {
	p, l := plannedTwo(t)
	retried := find(t, l, "alpha", "a.spec.ts", "math"+sep+"retries once")
	flaky := entry{test: retried, attempts: []attempt{{status: "failed", retry: 0, ms: 3, msg: "boom"}, {status: "passed", retry: 1, ms: 8}}}
	reports := reportsOf(t, p, map[string]entry{retried.ID: flaky})
	if err := p.Check(reports); err != nil {
		t.Fatalf("a test retried and passed was counted twice: %v", err)
	}
	rep, err := playwright.ReadReport(reports[shardOf(p, retried.ID)-1])
	if err != nil {
		t.Fatal(err)
	}
	var got playwright.Result
	for _, r := range rep.Results {
		if r.ID == retried.ID {
			got = r
		}
	}
	if got.Outcome != playwright.OutcomeFlaky || got.Attempts != 2 || got.Retries != 1 || got.Duration != 8*time.Millisecond || !got.Passed() {
		t.Fatalf("result %+v", got)
	}
	failing := entry{test: retried, attempts: []attempt{{status: "failed", ms: 3}, {status: "timedOut", retry: 1, ms: 9, msg: "late"}}}
	rep, _ = playwright.ReadReport(reportsOf(t, p, map[string]entry{retried.ID: failing})[shardOf(p, retried.ID)-1])
	for _, r := range rep.Results {
		if r.ID == retried.ID && (r.Outcome != playwright.OutcomeFailed || r.Passed()) {
			t.Fatalf("retried and failed: %+v", r)
		}
	}
}

func TestCheckFindsAMissingADoubledAndAnUnplannedTest(t *testing.T) {
	p, l := plannedTwo(t)
	reports := reportsOf(t, p, nil)
	if err := p.Check(reports[:1]); !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "missing ") {
		t.Fatalf("missing: %v", err)
	}
	if err := p.Check(append(slices.Clone(reports), reports[0])); !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "doubled ") {
		t.Fatalf("doubled: %v", err)
	}
	added := playwright.Test{ID: "alpha" + sep + "a.spec.ts:4" + sep + "added later", Project: "alpha", File: "a.spec.ts", Line: 4, Title: "added later"}
	extra := append(slices.Clone(reports), reportJSON(t, passed(added, 5)))
	err := p.Check(extra)
	if !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "unexpected "+added.ID) {
		t.Fatalf("a test added after planning: %v", err)
	}
	moved := l
	moved.Tests = append(slices.Clone(l.Tests), added)
	if moved.Digest() == p.Digest {
		t.Fatal("a re-listing does not see the added test")
	}
}

func TestCheckCountsATestWithNoResultAsNotRun(t *testing.T) {
	p, l := plannedTwo(t)
	skipped := find(t, l, "alpha", "serial.spec.ts", "checkout flow"+sep+"adds item")
	empty := entry{test: skipped}
	err := p.Check(reportsOf(t, p, map[string]entry{skipped.ID: empty}))
	if !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "missing "+skipped.ID) {
		t.Fatalf("selected but never executed: %v", err)
	}
}

func TestReadReportSeparatesSkippedFromDidNotRun(t *testing.T) {
	l := serialListing(t)
	declared := entry{test: l.Tests[0], expected: "skipped", attempts: []attempt{{status: "skipped"}}}
	cascade := entry{test: l.Tests[1], attempts: []attempt{{status: "skipped"}}}
	interrupted := entry{test: l.Tests[2], attempts: []attempt{{status: "interrupted", ms: 4}}}
	rep, err := playwright.ReadReport(reportJSON(t, declared, cascade, interrupted, passed(l.Tests[3], 1)))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]playwright.Outcome{}
	for _, r := range rep.Results {
		got[r.ID] = r.Outcome
	}
	if got[l.Tests[0].ID] != playwright.OutcomeSkipped || got[l.Tests[1].ID] != playwright.OutcomeDidNotRun ||
		got[l.Tests[2].ID] != playwright.OutcomeDidNotRun || got[l.Tests[3].ID] != playwright.OutcomePassed {
		t.Fatalf("outcomes %v", got)
	}
}

func TestReadReportSkipsLogNoiseBeforeTheDocument(t *testing.T) {
	l := serialListing(t)
	raw := append([]byte("Running 1 test using 1 worker\n"), reportJSON(t, passed(l.Tests[0], 2))...)
	rep, err := playwright.ReadReport(raw)
	if err != nil || len(rep.Results) != 1 {
		t.Fatalf("%v %+v", err, rep)
	}
	if _, err := playwright.ReadReport([]byte("not json")); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestSummarizeMergesShardsAndRendersMarkdown(t *testing.T) {
	p, l := plannedTwo(t)
	retried := find(t, l, "alpha", "a.spec.ts", "math"+sep+"retries once")
	broken := find(t, l, "beta", "b.spec.ts", "holds")
	byID := map[string]entry{
		retried.ID: {test: retried, attempts: []attempt{{status: "failed", ms: 3}, {status: "passed", retry: 1, ms: 8}}},
		broken.ID:  {test: broken, attempts: []attempt{{status: "failed", ms: 3, msg: "expected 1\nreceived 2"}, {status: "failed", retry: 1, ms: 4, msg: "expected 1\nreceived 2"}}},
	}
	reports := reportsOf(t, p, byID)
	in := []playwright.ShardInput{
		{Name: "1", Report: reports[0], Wall: 61 * time.Second, ExitCode: 0},
		{Name: "2", Report: reports[1], Wall: 58 * time.Second, ExitCode: 1},
	}
	s, err := playwright.Summarize(in)
	if err != nil {
		t.Fatal(err)
	}
	if s.Passed != 18 || s.Flaky != 1 || s.Failed != 1 || s.OK() {
		t.Fatalf("summary %+v", s)
	}
	md := s.Markdown(p.Check(reports))
	for _, want := range []string{"### Playwright: FAIL", "20 tests: 18 passed, 1 flaky, 1 failed", "every listed test ran exactly once", "| 1 | ", "expected 1", "Flaky (failed, then passed on retry):", retried.ID} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown lacks %q:\n%s", want, md)
		}
	}
	green, err := playwright.Summarize([]playwright.ShardInput{{Name: "1", Report: reports[0]}})
	if err != nil || !green.OK() && green.Failed == 0 {
		t.Fatalf("green %+v %v", green, err)
	}
	incomplete := green.Markdown(errors.New("missing x"))
	if !strings.Contains(incomplete, "Completeness: FAILED. missing x") || !strings.Contains(incomplete, "FAIL") {
		t.Fatalf("incomplete:\n%s", incomplete)
	}
}

const junitOne = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites id="" name="" tests="2" failures="1" skipped="0" errors="0" time="12.5">
  <testsuite name="a.spec.ts" timestamp="2026-12-08T10:00:00.000Z" hostname="alpha" tests="2" failures="1" skipped="0" time="3.4" errors="0">
    <testcase name="adds" classname="a.spec.ts" time="0.4"></testcase>
    <testcase name="math › multiplies" classname="a.spec.ts" time="3"><failure message="a.spec.ts:8:7 multiplies" type="FAILURE">boom</failure></testcase>
  </testsuite>
</testsuites>`

const junitTwo = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites id="" name="" tests="2" failures="0" skipped="1" errors="0" time="9">
  <testsuite name="a.spec.ts" timestamp="2026-12-08T10:00:01.000Z" hostname="alpha" tests="1" failures="0" skipped="1" time="0.1" errors="0">
    <testcase name="math › retries once" classname="a.spec.ts" time="0.1"><skipped/></testcase>
  </testsuite>
  <testsuite name="a.spec.ts" timestamp="2026-12-08T10:00:01.000Z" hostname="beta" tests="1" failures="0" skipped="0" time="0.2" errors="0">
    <testcase name="adds" classname="a.spec.ts" time="0.2"></testcase>
  </testsuite>
</testsuites>`

func TestMergeJUnitSumsSuitesOfTheSameFileAndProject(t *testing.T) {
	a, err := playwright.MergeJUnit([][]byte{[]byte(junitOne), []byte(junitTwo)})
	if err != nil {
		t.Fatal(err)
	}
	b, err := playwright.MergeJUnit([][]byte{[]byte(junitTwo), []byte(junitOne)})
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("merge depends on the order:\n%s\n%s", a, b)
	}
	for _, want := range []string{`tests="4"`, `failures="1"`, `skipped="1"`, `time="12.5"`, `hostname="alpha"`, `hostname="beta"`, "<failure", "<skipped"} {
		if !strings.Contains(string(a), want) {
			t.Fatalf("merged junit lacks %s:\n%s", want, a)
		}
	}
	if strings.Count(string(a), "<testsuite ") != 2 {
		t.Fatalf("suites of one file and project were not joined:\n%s", a)
	}
	if _, err := playwright.MergeJUnit([][]byte{[]byte("<nope")}); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestReadJUnitMatchesCasesToListedTests(t *testing.T) {
	l := serialListing(t)
	got, unmatched, err := playwright.ReadJUnit([]byte(junitOne), l)
	if err != nil || unmatched != 0 || len(got) != 2 {
		t.Fatalf("%v %d %+v", err, unmatched, got)
	}
	byID := map[string]playwright.Result{}
	for _, r := range got {
		byID[r.ID] = r
	}
	mult := find(t, l, "alpha", "a.spec.ts", "math"+sep+"multiplies")
	if byID[mult.ID].Outcome != playwright.OutcomeFailed || byID[mult.ID].Duration != 3*time.Second {
		t.Fatalf("multiplies %+v", byID[mult.ID])
	}
	two, unmatched, err := playwright.ReadJUnit([]byte(junitTwo), playwright.Listing{Tests: l.Tests[:1]})
	if err != nil || unmatched != 2 || len(two) != 0 {
		t.Fatalf("%v %d %+v", err, unmatched, two)
	}
	skipped := find(t, l, "alpha", "a.spec.ts", "math"+sep+"retries once")
	two, _, _ = playwright.ReadJUnit([]byte(junitTwo), l)
	for _, r := range two {
		if r.ID == skipped.ID && r.Outcome != playwright.OutcomeSkipped {
			t.Fatalf("skipped case %+v", r)
		}
	}
}
