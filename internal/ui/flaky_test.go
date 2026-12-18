package ui

import (
	"net/http/httptest"
	"testing"
)

func TestFlakyListAndDetail(t *testing.T) {
	a := thApp(t, thRuns(), thTest)
	c, err := a.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	v, err := a.flaky(c, httptest.NewRequest("GET", "/api/flaky", nil))
	if err != nil {
		t.Fatal(err)
	}
	d := v.(flakyDoc)
	if d.Count != 1 || d.New7d != 1 || len(d.Items) != 1 {
		t.Fatalf("doc wrong: %+v", d)
	}
	it := d.Items[0]
	if it.Test != "TestEvict" || it.Failed != 2 || it.Runs != 4 || it.Seen != 4 || it.FirstRun != 2 || len(it.FailedRuns) != 2 || len(it.RetriedRuns) != 1 || it.Retries != 1 {
		t.Fatalf("item wrong: %+v", it)
	}
	if len(it.SameCommit) != 1 || it.SameCommit[0].Commit != "bbbbbbb" || len(it.SameCommit[0].Failed) != 1 || len(it.SameCommit[0].Retried) != 1 {
		t.Fatalf("same commit wrong: %+v", it.SameCommit)
	}
	if it.Finding == 0 || it.Prompt == nil {
		t.Fatalf("finding missing: %+v", it)
	}
}

func TestFlakyEmptyIsNotNil(t *testing.T) {
	a := thApp(t, thRuns())
	c, _ := a.Corpus()
	v, _ := a.flaky(c, httptest.NewRequest("GET", "/api/flaky", nil))
	if d := v.(flakyDoc); d.Items == nil || d.Count != 0 {
		t.Fatalf("doc wrong: %+v", d)
	}
}
