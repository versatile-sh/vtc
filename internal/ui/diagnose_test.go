package ui

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDiagnoseExplainsTheLimitCountsSubtestsAndMatchesTheFinding(t *testing.T) {
	a, c := rdApp(t)
	d := get(t, a.diagnose, c, "ref", "2", "step", "test#01").(diagnoseDoc)
	l := d.Limit
	if d.Unit.Name != "example.com/m/a.TestBig" || d.Finding == nil || d.Finding.Kind != "dominant-test" || d.Prompt == nil || d.Title != "Split TestBig" {
		t.Fatalf("doc %+v", d)
	}
	if l.WorkMS != 13_000 || l.Shards != 2 || l.MeanMS != 6_500 || l.LongestMS != 7_200 || l.BoundMS != 7_200 || l.SplitMS != 6_500 || l.NextMS != 3_000 || !l.CannotMoveOut || len(l.Bars) != 2 || !l.Bars[0].Current {
		t.Fatalf("limit %+v", l)
	}
	if !d.Whole.Known || d.Whole.Subtests != 2 || !d.Whole.IsTest || d.Confirm != nil {
		t.Fatalf("whole %+v confirm %+v", d.Whole, d.Confirm)
	}
}

func TestDiagnoseCountsTheRunsThatBeatTheBaselineAfterTheHandoff(t *testing.T) {
	a, c := rdApp(t)
	d := get(t, a.diagnose, c, "ref", "1", "step", "test#01").(diagnoseDoc)
	if d.Finding == nil {
		t.Fatal("no finding")
	}
	if err := AddHandoff(a.src.State, Handoff{Finding: d.Finding.N, Key: d.Finding.Key, Branch: "feat/split", BaselineMS: 12_000, At: t0.Add(30 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	d = get(t, a.diagnose, c, "ref", "3", "step", "test#01").(diagnoseDoc)
	if d.Confirm == nil || d.Confirm.Seen != 2 || d.Confirm.Faster != 2 || d.Confirm.Of != 5 || d.Confirm.Branch != "feat/split" {
		t.Fatalf("confirm %+v", d.Confirm)
	}
}

func TestDiagnoseUnknownRunOrStep(t *testing.T) {
	a, c := rdApp(t)
	for _, p := range [][2]string{{"99", "test#01"}, {"1", "nope"}} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.SetPathValue("ref", p[0])
		r.SetPathValue("step", p[1])
		if _, err := a.diagnose(c, r); !errors.Is(err, errNotFound) {
			t.Fatalf("%v: %v", p, err)
		}
	}
}
