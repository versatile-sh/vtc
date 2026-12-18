package ui

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func insightApp(t *testing.T) *App {
	t.Helper()
	root, state := fixture(t)
	return New(Source{Root: root, State: state, Project: Project{DefaultBranch: "main"}, Now: func() time.Time { return t0.Add(3 * time.Hour) }})
}

func TestInsightsCountsStatesSelectsByNumberAndSuggestsABranch(t *testing.T) {
	a := insightApp(t)
	c, _ := a.Corpus()
	doc, err := a.insights(c, httptest.NewRequest("GET", "/api/insights", nil))
	if err != nil {
		t.Fatal(err)
	}
	d := doc.(insightsDoc)
	if d.Counts.All != 2 || d.Counts.Open != 2 || d.Prompt == nil || d.Selected != d.Findings[0].N || d.WindowDays != 30 {
		t.Fatalf("doc %+v", d)
	}
	other := d.Findings[1]
	doc, err = a.insights(c, httptest.NewRequest("GET", "/api/insights?n="+nstr(other.N), nil))
	if err != nil || doc.(insightsDoc).Selected != other.N || !strings.HasPrefix(doc.(insightsDoc).Branch, "fix/"+nstr(other.N)+"-") {
		t.Fatalf("selected %+v %v", doc, err)
	}
	if _, err := a.insights(c, httptest.NewRequest("GET", "/api/insights?n=99", nil)); !errors.Is(err, errNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := a.insights(c, httptest.NewRequest("GET", "/api/insights?n=x", nil)); err == nil {
		t.Fatal("bad number accepted")
	}
}

func TestInsightsShowTheHandoffOfAFinding(t *testing.T) {
	a := insightApp(t)
	c, _ := a.Corpus()
	all, _ := a.findingsOf(c)
	if err := AddHandoff(a.src.State, Handoff{Finding: all[0].N, Key: all[0].Key, Branch: "fix/x", At: t0}); err != nil {
		t.Fatal(err)
	}
	doc, _ := a.insights(c, httptest.NewRequest("GET", "/api/insights", nil))
	if h := doc.(insightsDoc).Findings[0].Handoff; h == nil || h.Branch != "fix/x" {
		t.Fatalf("handoff %+v", h)
	}
}
