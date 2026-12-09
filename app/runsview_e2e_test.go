package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/runrec"
)

func TestRunsListsInspectsAndTrendsTheRunRecords(t *testing.T) {
	env := newEnv(t, setup(t))
	if r := cli(t, env, "runs"); r.code != app.ExitOK || !strings.Contains(r.stdout, "no run records") {
		t.Fatalf("no records: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	for range 2 {
		if r := cli(t, env, "run"); r.code != app.ExitOK {
			t.Fatalf("%s%s", r.stdout, r.stderr)
		}
	}
	var list struct {
		Schema string `json:"schema"`
		Runs   []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			Status string `json:"status"`
		} `json:"runs"`
	}
	r := cli(t, env, "runs", "--json", "-n", "5")
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil || r.code != app.ExitOK || list.Schema != "shinsoku.runs/1" || len(list.Runs) != 2 || list.Runs[0].ID <= list.Runs[1].ID {
		t.Fatalf("list: exit %d %v %+v\n%s", r.code, err, list, r.stderr)
	}
	newest := list.Runs[0].ID
	var rec runrec.Record
	r = cli(t, env, "runs", newest, "--json")
	if err := json.Unmarshal([]byte(r.stdout), &rec); err != nil || rec.Schema != runrec.Schema || rec.ID != newest || len(rec.Steps) == 0 {
		t.Fatalf("inspect: exit %d %v %+v\n%s", r.code, err, rec, r.stderr)
	}
	if r := cli(t, env, "runs", newest); r.code != app.ExitOK || !strings.HasPrefix(r.stdout, newest+"  run check") || !strings.Contains(r.stdout, "STEP") {
		t.Fatalf("inspect text: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, env, "runs", "nosuch", "--json"); r.code != app.ExitUsage || !strings.Contains(r.stderr, `"code":"VTC-E020"`) {
		t.Fatalf("unknown run: exit %d\n%s", r.code, r.stderr)
	}
	var tr struct {
		Schema string            `json:"schema"`
		Runs   int               `json:"runs"`
		Flaky  []json.RawMessage `json:"flaky"`
	}
	r = cli(t, env, "runs", "trends", "--json", "--runs", "1")
	if err := json.Unmarshal([]byte(r.stdout), &tr); err != nil || tr.Schema != "shinsoku.runs.trends/1" || tr.Runs != 1 || tr.Flaky == nil {
		t.Fatalf("trends: exit %d %v %+v\n%s", r.code, err, tr, r.stderr)
	}
	if r := cli(t, env, "runs", "--top", "0"); r.code != app.ExitUsage {
		t.Fatalf("--top 0: exit %d", r.code)
	}
}
