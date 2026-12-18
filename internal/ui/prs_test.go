package ui

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func prApp(t *testing.T) *App {
	t.Helper()
	root, state := fixture(t)
	write(t, root, record("20261215T150000Z-ccccccc-parallel", "feat/x", "ccccccc", 3*time.Hour, "failed",
		unit("example.com/m/a.TestBig", "pass", 6_000), unit("example.com/m/a.TestNew", "fail", 100)))
	return New(Source{Root: root, State: state, Project: Project{DefaultBranch: "main"}, Git: stubGit{}, Now: func() time.Time { return t0.Add(5 * time.Hour) }})
}

func TestPRsListBranchesAgainstTheDefaultBranch(t *testing.T) {
	a := prApp(t)
	c, _ := a.Corpus()
	doc, err := a.prs(c, httptest.NewRequest("GET", "/api/prs", nil))
	if err != nil {
		t.Fatal(err)
	}
	d := doc.(prsDoc)
	if len(d.Branches) != 1 {
		t.Fatalf("%+v", d)
	}
	b := d.Branches[0]
	if b.Branch != "feat/x" || b.Subject != "subject of ccccccc" || b.Added != 1 || b.Removed != 1 || b.MedianMS != 10_000 || b.Status != "failed" {
		t.Fatalf("row %+v", b)
	}
}

func TestPRDetailAccountsIDsAndWritesTheCheckPreview(t *testing.T) {
	a := prApp(t)
	c, _ := a.Corpus()
	req := httptest.NewRequest("GET", "/api/prs/feat/x", nil)
	req.SetPathValue("branch", "feat/x")
	doc, err := a.pr(c, req)
	if err != nil {
		t.Fatal(err)
	}
	d := doc.(prDoc)
	if len(d.Accounting.Added) != 1 || d.Accounting.Same != 1 || len(d.Accounting.Removed) != 1 || d.Metrics.NewFailures != 1 || d.Verdict != "failed" {
		t.Fatalf("%+v", d)
	}
	if !strings.Contains(d.Check, "FAILED") || !strings.Contains(d.Check, "1 new failure ") {
		t.Fatalf("check %q", d.Check)
	}
	req.SetPathValue("branch", "main")
	if _, err := a.pr(c, req); !errors.Is(err, errNotFound) {
		t.Fatalf("default branch: %v", err)
	}
	req.SetPathValue("branch", "nope")
	if _, err := a.pr(c, req); !errors.Is(err, errNotFound) {
		t.Fatalf("unknown branch: %v", err)
	}
}
