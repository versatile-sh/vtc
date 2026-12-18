package ui

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/runrec"
)

const streamEvents = `{"Time":"2026-12-15T13:00:01Z","Action":"run","Package":"example.com/m/a","Test":"TestBig"}
{"Time":"2026-12-15T13:00:02Z","Action":"pass","Package":"example.com/m/a","Test":"TestBig/one","Elapsed":1}
{"Time":"2026-12-15T13:00:02Z","Action":"pass","Package":"example.com/m/a","Test":"TestBig/two","Elapsed":1}
{"Time":"2026-12-15T13:00:03Z","Action":"pass","Package":"example.com/m/a","Test":"TestBig","Elapsed":7}
{"Time":"2026-12-15T13:00:03Z","Action":"run","Package":"example.com/m/a","Test":"TestEdge"}
{"Time":"2026-12-15T13:00:04Z","Action":"output","Package":"example.com/m/a","Test":"TestEdge","Output":"edge_test.go:9: context deadline exceeded after 120s\n"}
{"Time":"2026-12-15T13:00:05Z","Action":"fail","Package":"example.com/m/a","Test":"TestEdge","Elapsed":0.3}
`

func withStream(t *testing.T, root string, r runrec.Record) {
	t.Helper()
	dir := filepath.Join(root, r.ID)
	if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte(`{"steps":[{"id":"test#01","results":"test.json"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.json"), []byte(streamEvents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func rdApp(t *testing.T) (*App, *Corpus) {
	t.Helper()
	dir := t.TempDir()
	root, state := filepath.Join(dir, "runs"), filepath.Join(dir, "ui")
	first := record("20261215T120000Z-aaaaaaa-parallel", "main", "aaaaaaa", 0, "passed", unit("example.com/m/a.TestBig", "pass", 7_000))
	bad := record("20261215T130000Z-bbbbbbb-parallel", "main", "bbbbbbb", time.Hour, "failed", unit("example.com/m/a.TestBig", "pass", 7_200), unit("example.com/m/a.TestEdge", "fail", 300))
	again := record("20261215T140000Z-ccccccc-parallel", "main", "ccccccc", 2*time.Hour, "failed", unit("example.com/m/a.TestBig", "pass", 7_000), unit("example.com/m/a.TestEdge", "fail", 300))
	retry := unit("example.com/m/a.TestBig", "pass", 7_000)
	retry.Retries = 1
	again.Tests[0] = retry
	write(t, root, first, bad, again)
	withStream(t, root, bad)
	a := New(Source{Root: root, State: state, Project: Project{Name: "demo", Module: "example.com/m", DefaultBranch: "main", Gates: []string{}}, Now: func() time.Time { return t0.Add(5 * time.Hour) }})
	c, err := a.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	return a, c
}

func get(t *testing.T, v view, c *Corpus, pairs ...string) any {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for i := 0; i < len(pairs); i += 2 {
		r.SetPathValue(pairs[i], pairs[i+1])
	}
	doc, err := v(c, r)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestRunShowsTheFailureItsPromptAndTheComparisonWithThePreviousRun(t *testing.T) {
	a, c := rdApp(t)
	d := get(t, a.run, c, "ref", "2").(rnDoc)
	if d.Title != "One test timed out on test#01" || d.Current.Failed != 1 || d.Current.Timeouts != 1 {
		t.Fatalf("title %q current %+v", d.Title, d.Current)
	}
	f := d.Failures[0]
	if f.Test != "TestEdge" || !f.Timeout || len(f.Excerpt) == 0 || f.Prompt == nil || f.Finding == 0 || len(f.Runs) != 2 || !strings.Contains(f.Command, "^TestEdge$") {
		t.Fatalf("failure %+v", f)
	}
	if d.Previous == nil || d.Previous.N != 1 || d.Previous.Status != "passed" {
		t.Fatalf("previous %+v", d.Previous)
	}
	if d.Metrics.Failed != 1 || d.Metrics.WorkMS != 13_000 || d.Metrics.EstimateMS != 13_000 || d.Metrics.Attempts != d.Metrics.Tests || len(d.Rows) != 2 || d.Rows[0].Workload != "TestBig" || d.Slowest != "test#01" {
		t.Fatalf("metrics %+v rows %+v slowest %s", d.Metrics, d.Rows, d.Slowest)
	}
}

func TestRunListsRecoveredTestsAndCountsRetriesAsAttempts(t *testing.T) {
	a, c := rdApp(t)
	d := get(t, a.run, c, "ref", "3").(rnDoc)
	if len(d.Recovered) != 1 || d.Recovered[0].Name != "example.com/m/a.TestBig" || d.Recovered[0].Attempts != 2 {
		t.Fatalf("recovered %+v", d.Recovered)
	}
	if d.Metrics.Retries != 1 || d.Metrics.Attempts != d.Metrics.Tests+1 || d.Current.Recovered != 1 {
		t.Fatalf("metrics %+v", d.Metrics)
	}
	if len(d.Failures[0].Excerpt) != 0 || d.Failures[0].Timeout {
		t.Fatalf("a run with no stream keeps no excerpt: %+v", d.Failures[0])
	}
}

func TestRunPassedTitleAndUnknownRun(t *testing.T) {
	a, c := rdApp(t)
	d := get(t, a.run, c, "ref", "1").(rnDoc)
	if d.Title != "All 1 tests passed" || d.Previous != nil || len(d.Failures) != 0 || d.Failures == nil {
		t.Fatalf("doc %+v", d)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetPathValue("ref", "99")
	if _, err := a.run(c, r); !errors.Is(err, errNotFound) {
		t.Fatalf("err %v", err)
	}
}
