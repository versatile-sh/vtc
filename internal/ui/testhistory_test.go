package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/runrec"
	"github.com/versatile-sh/vtc/schema"
)

const thTest = "m/cache.TestEvict"

type thRun struct {
	id, commit, outcome string
	retries             int
	output              string
	absent              bool
}

func thApp(t *testing.T, runs []thRun, flakyNames ...string) *App {
	t.Helper()
	root, state := filepath.Join(t.TempDir(), "runs"), t.TempDir()
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	for i, r := range runs {
		rec := runrec.Record{Schema: runrec.Schema, ID: r.id, Kind: runrec.KindRun, Gate: "check", Git: runrec.Git{Commit: r.commit, Branch: "main"},
			Start: base.Add(time.Duration(i) * time.Hour), End: base.Add(time.Duration(i)*time.Hour + time.Minute), WallMS: 60_000, HostCPUs: 4,
			Status: "passed", Steps: []runrec.Step{{ID: "test#1", Status: "passed", WallMS: 60_000}}, Packages: []runrec.Unit{}, Flaky: []runrec.Flaky{}, Hints: []runrec.Hint{}}
		if r.outcome == "fail" {
			rec.Status, rec.Steps[0].Status = "failed", "failed"
		}
		if !r.absent {
			rec.Tests = []runrec.Unit{{Name: thTest, Package: "m/cache", Step: "test#1", Outcome: r.outcome, MS: 1_500, Retries: r.retries}}
		}
		if _, err := runrec.Write(root, rec, 0); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, r.id)
		rep, _ := json.Marshal(schema.Report{Steps: []schema.StepRun{{ID: "test#1", Results: "results.jsonl"}}})
		stream := fmt.Sprintf(`{"Action":"output","Package":"m/cache","Test":"TestEvict","Output":%q}`+"\n"+`{"Action":"fail","Package":"m/cache","Test":"TestEvict","Elapsed":1.5}`+"\n", r.output)
		if err := os.WriteFile(filepath.Join(dir, "report.json"), rep, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "results.jsonl"), []byte(stream), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return New(Source{Root: root, State: state, Project: Project{Name: "shop", Module: "m", DefaultBranch: "main"}, Now: func() time.Time { return time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC) },
		Flaky: func() ([]FlakyTest, error) {
			out := []FlakyTest{}
			for _, n := range flakyNames {
				out = append(out, FlakyTest{Name: n, Failed: 2, Runs: 4, Source: "runs", Label: "flaky"})
			}
			return out, nil
		}})
}

func thRuns() []thRun {
	return []thRun{
		{id: "20261210T100000Z-aaaaaaa-check", commit: "aaaaaaa", outcome: "pass"},
		{id: "20261210T110000Z-bbbbbbb-check", commit: "bbbbbbb", outcome: "fail", output: "    cache_test.go:212: evicted 0 entries, want 1 after 30ms\n"},
		{id: "20261210T120000Z-bbbbbbb-check", commit: "bbbbbbb", outcome: "pass", retries: 1},
		{id: "20261210T130000Z-ccccccc-check", commit: "ccccccc", outcome: "fail", output: "    cache_test.go:212: evicted 7 entries, want 1 after 41ms\n"},
		{id: "20261210T140000Z-ddddddd-check", commit: "ddddddd", absent: true},
	}
}

func thGet(t *testing.T, a *App, url string) testDoc {
	t.Helper()
	c, err := a.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	v, err := a.test(c, httptest.NewRequest("GET", url, nil))
	if err != nil {
		t.Fatal(err)
	}
	return v.(testDoc)
}

func TestTestHistoryOfOneTest(t *testing.T) {
	a := thApp(t, thRuns(), thTest)
	d := thGet(t, a, "/api/test?name="+thTest)
	if d.Package != "m/cache" || d.Test != "TestEvict" || d.State != "failing" || d.Language != "Go" {
		t.Fatalf("header wrong: %+v", d)
	}
	if m := d.Metrics; m.Runs != 4 || m.Failed != 2 || m.Recovered != 1 || m.Retries != 1 || m.MedianMS != 1_500 {
		t.Fatalf("metrics wrong: %+v", m)
	}
	got := []string{}
	for _, m := range d.Timeline {
		got = append(got, m.Outcome)
	}
	if fmt.Sprint(got) != "[pass fail retried fail absent]" || d.Marker != 1 {
		t.Fatalf("timeline %v marker %d", got, d.Marker)
	}
	if d.FirstFailure == nil || d.FirstFailure.Run != 2 {
		t.Fatalf("first failure wrong: %+v", d.FirstFailure)
	}
	if len(d.Signatures) != 1 || d.Signatures[0].Signature != "cache_test.go:<N>: evicted <N> entries, want <N> after <N>" || d.Signatures[0].Count != 2 || len(d.Failures) != 2 || d.Failures[0].Run != 4 {
		t.Fatalf("signatures wrong: %+v failures %+v", d.Signatures, d.Failures)
	}
	if d.Finding == nil || d.Prompt == nil || d.Prompt.Finding != d.Finding.N {
		t.Fatalf("finding or prompt missing: %+v", d.Finding)
	}
	if d.Reproduce != "go test ./cache -count=1 -run '^TestEvict$' -v" || len(d.HostCPUs) != 1 || d.HostCPUs[0] != 4 {
		t.Fatalf("reproduce %q cpus %v", d.Reproduce, d.HostCPUs)
	}
}

func TestTestHistoryPickerAndUnknown(t *testing.T) {
	a := thApp(t, thRuns())
	d := thGet(t, a, "/api/test")
	if len(d.Picks) != 1 || d.Picks[0].Name != thTest || d.Picks[0].State != "failing" || d.Picks[0].Failed != 2 || d.Timeline == nil || d.Failures == nil {
		t.Fatalf("picker wrong: %+v", d.Picks)
	}
	c, _ := a.Corpus()
	if _, err := a.test(c, httptest.NewRequest("GET", "/api/test?name=m/none.TestNone", nil)); !errors.Is(err, errNotFound) {
		t.Fatalf("want errNotFound, got %v", err)
	}
}
