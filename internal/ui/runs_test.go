package ui

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestRunsNewestFirstWithRatioAndFailures(t *testing.T) {
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	a := ovApp(t,
		ovRec("20261210T100000Z-aaaaaaa-check", "main", "aaaaaaa", "passed", base, 10_000, false),
		ovRec("20261212T100000Z-ccccccc-check", "feat/x", "ccccccc", "failed", base.Add(48*time.Hour), 11_000, true),
	)
	c, err := a.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	v, err := a.runs(c, httptest.NewRequest("GET", "/api/runs", nil))
	if err != nil {
		t.Fatal(err)
	}
	d := v.(runsDoc)
	if d.Total != 2 || d.Runs[0].N != 2 || d.Runs[0].Failed != 1 || len(d.Branches) != 2 {
		t.Fatalf("doc wrong: %+v", d)
	}
	if r := d.Runs[1]; r.Ratio < 1 || r.LimitStep != "test#1" || r.LimitTest != "m/a.TestBig" || r.Partial != "" {
		t.Fatalf("row wrong: %+v", r)
	}
}
