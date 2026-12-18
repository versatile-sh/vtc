package app_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

func TestInsightNumbersTheFindingsOfTheRunsAndPrintsTheirPrompts(t *testing.T) {
	env := newEnv(t, setup(t))
	if r := cli(t, env, "insight"); r.code != app.ExitOK || !strings.Contains(r.stdout, "no finding") {
		t.Fatalf("no runs: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, env, "run"); r.code != app.ExitOK {
		t.Fatalf("%s%s", r.stdout, r.stderr)
	}
	var doc struct {
		Schema   string `json:"schema"`
		Findings []struct {
			N     int    `json:"n"`
			State string `json:"state"`
		} `json:"findings"`
	}
	r := cli(t, env, "insight", "--json")
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || r.code != app.ExitOK || doc.Schema != "vtc.insights/1" || doc.Findings == nil {
		t.Fatalf("list: exit %d %v\n%s%s", r.code, err, r.stdout, r.stderr)
	}
	if r := cli(t, env, "insight", "999", "--prompt"); r.code != app.ExitUsage {
		t.Fatalf("unknown finding: exit %d\n%s", r.code, r.stderr)
	}
	if r := cli(t, env, "insight", "--prompt"); r.code != app.ExitUsage {
		t.Fatalf("--prompt without a number: exit %d", r.code)
	}
	for _, f := range doc.Findings {
		r := cli(t, env, "insight", "#"+strconv.Itoa(f.N), "--prompt")
		if r.code != app.ExitOK || !strings.HasPrefix(r.stdout, "## Goal") || !strings.Contains(r.stdout, "template v1") {
			t.Fatalf("prompt %d: exit %d\n%s%s", f.N, r.code, r.stdout, r.stderr)
		}
	}
}

func TestUIRefusesAnAddressOtherMachinesCanReach(t *testing.T) {
	env := newEnv(t, setup(t))
	for _, addr := range []string{"0.0.0.0:7357", "192.168.1.2:80", ":7357", "localhost"} {
		if r := cli(t, env, "ui", "--addr", addr); r.code != app.ExitUsage {
			t.Fatalf("--addr %s: exit %d\n%s%s", addr, r.code, r.stdout, r.stderr)
		}
	}
}
