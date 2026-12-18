package ui

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"
)

type stubGit struct{ merged map[string]bool }

func (g stubGit) IsAncestor(_ context.Context, commit, _ string) bool { return g.merged[commit] }
func (g stubGit) Subject(_ context.Context, commit string) string     { return "subject of " + commit }

func agentRows(t *testing.T, a *App) agentDoc {
	t.Helper()
	c, err := a.Corpus()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := a.agent(c, httptest.NewRequest("GET", "/api/agent", nil))
	if err != nil {
		t.Fatal(err)
	}
	return doc.(agentDoc)
}

func TestAgentQueueMovesFromSentToConfirmed(t *testing.T) {
	root, state := fixture(t)
	a := New(Source{Root: root, State: state, Project: Project{DefaultBranch: "main"}, Git: stubGit{merged: map[string]bool{}},
		Now: func() time.Time { return t0.Add(10 * time.Hour) }})
	c, _ := a.Corpus()
	all, _ := a.findingsOf(c)
	f := all[0]
	if err := AddHandoff(state, Handoff{Finding: f.N, Key: f.Key, Branch: "fix/a", BaselineMS: 10_000, At: t0.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if d := agentRows(t, a); len(d.Handoffs) != 1 || d.Handoffs[0].State != "sent" || d.Counts["sent"] != 1 || d.Counts["all"] != 1 {
		t.Fatalf("sent %+v", d)
	}
	write(t, root, record("20261215T150000Z-ccccccc-parallel", "fix/a", "ccccccc", 3*time.Hour, "passed"))
	if d := agentRows(t, a); d.Handoffs[0].State != "checking" || d.Handoffs[0].CheckRun == 0 {
		t.Fatalf("checking %+v", d.Handoffs[0])
	}
	a.src.Git = stubGit{merged: map[string]bool{"ccccccc": true}}
	for i := 0; i < 5; i++ {
		write(t, root, record("20261216T1"+nstr(i)+"0000Z-eeeeeee-parallel", "main", "eeeeeee", time.Duration(24+i)*time.Hour, "passed"))
	}
	d := agentRows(t, a)
	if d.Handoffs[0].State != "confirmed" || len(d.Handoffs[0].Confirming) != 5 || !d.Handoffs[0].Merged {
		t.Fatalf("confirmed %+v", d.Handoffs[0])
	}
}

func TestAgentFailedBranchRunFailsTheHandoff(t *testing.T) {
	root, state := fixture(t)
	a := New(Source{Root: root, State: state, Project: Project{DefaultBranch: "main"}, Now: func() time.Time { return t0.Add(10 * time.Hour) }})
	c, _ := a.Corpus()
	all, _ := a.findingsOf(c)
	_ = AddHandoff(state, Handoff{Finding: all[0].N, Key: all[0].Key, Branch: "fix/a", At: t0})
	write(t, root, record("20261215T150000Z-ccccccc-parallel", "fix/a", "ccccccc", 3*time.Hour, "failed"))
	if d := agentRows(t, a); d.Handoffs[0].State != "failed" {
		t.Fatalf("%+v", d.Handoffs[0])
	}
}
