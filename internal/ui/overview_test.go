package ui

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/runrec"
)

func ovRec(id, branch, commit, status string, start time.Time, wall int64, failed bool) runrec.Record {
	r := runrec.Record{Schema: runrec.Schema, ID: id, Kind: runrec.KindRun, Git: runrec.Git{Commit: commit, Branch: branch}, Start: start,
		End: start.Add(time.Duration(wall) * time.Millisecond), WallMS: wall, Status: status, Gate: "check",
		Steps: []runrec.Step{
			{ID: "test#1", Status: status, WallMS: wall, EstimateMS: wall - 1000},
			{ID: "test#2", Status: "passed", WallMS: wall / 4, EstimateMS: wall / 4},
		},
		Tests:    []runrec.Unit{{Name: "m/a.TestBig", Package: "m/a", Step: "test#1", Outcome: "pass", MS: wall - 500}, {Name: "m/b.TestSmall", Package: "m/b", Step: "test#2", Outcome: "pass", MS: wall / 8}},
		Packages: []runrec.Unit{{Name: "m/a", Step: "test#1", Outcome: "pass", MS: wall - 400}},
	}
	if failed {
		r.Tests[1].Outcome = "fail"
		r.Tests[1].Step = "test#2"
		r.Steps[1].Status = "failed"
	}
	return r
}

func ovApp(t *testing.T, recs ...runrec.Record) *App {
	t.Helper()
	root, state := t.TempDir(), t.TempDir()
	for _, r := range recs {
		if _, err := runrec.Write(root, r, 0); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	return New(Source{Root: root, State: state, Project: Project{Name: "demo", DefaultBranch: "main", Gates: []string{}}, Now: func() time.Time { return now }})
}

func TestOverviewEmpty(t *testing.T) {
	a := ovApp(t)
	c, _ := a.Corpus()
	doc, err := a.overview(c, httptest.NewRequest("GET", "/api/overview", nil))
	if err != nil {
		t.Fatal(err)
	}
	if !doc.(overviewDoc).Empty {
		t.Fatal("want empty")
	}
}

func TestOverviewPlanSeriesAndFailures(t *testing.T) {
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	a := ovApp(t,
		ovRec("20261210T100000Z-aaaaaaa-check", "main", "aaaaaaa", "passed", base, 10_000, false),
		ovRec("20261211T100000Z-bbbbbbb-check", "feat/x", "bbbbbbb", "passed", base.Add(24*time.Hour), 12_000, false),
		ovRec("20261212T100000Z-ccccccc-check", "main", "ccccccc", "failed", base.Add(48*time.Hour), 11_000, true),
	)
	c, err := a.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	v, err := a.overview(c, httptest.NewRequest("GET", "/api/overview", nil))
	if err != nil {
		t.Fatal(err)
	}
	d := v.(overviewDoc)
	if d.Empty || len(d.Series) != 2 || d.Latest.Status != "failed" {
		t.Fatalf("series or latest wrong: %+v", d)
	}
	if d.Plan == nil || d.Plan.Step != "test#1" || d.Plan.CurrentMS != 11_000 || d.Plan.EstimateMS >= d.Plan.CurrentMS {
		t.Fatalf("plan wrong: %+v", d.Plan)
	}
	if d.FailedRuns != 1 || d.Runs != 2 || len(d.FailedTests) != 1 || d.FailedTests[0].Runs != 1 {
		t.Fatalf("failures wrong: %+v", d)
	}
	if d.Headline != "TestSmall failed in #3 on main" {
		t.Fatalf("headline: %q", d.Headline)
	}
}
