package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

type errorLine struct {
	Schema  string `json:"schema"`
	Code    string `json:"code"`
	Exit    int    `json:"exit"`
	Message string `json:"message"`
	Cause   string `json:"cause"`
	Fix     string `json:"fix"`
}

func TestErrorsAreOneJSONLineOnStderrWithJSON(t *testing.T) {
	project := setup(t)
	empty := t.TempDir()
	for _, c := range []struct {
		dir, code, message string
		args               []string
	}{
		{project, "VTC-E001", `unknown command "bogus"`, []string{"bogus", "--json"}},
		{project, "VTC-E002", "flag provided but not defined: -nope", []string{"ls", "--nope", "--json"}},
		{empty, "VTC-E010", "no shinsoku.yml in", []string{"ls", "--json"}},
		{project, "VTC-E012", `no gate "nope"`, []string{"ls", "--gate", "nope", "--json"}},
		{project, "VTC-E014", `no step "nope" in gate check`, []string{"plan", "nope", "--json"}},
		{project, "VTC-E014", "no error code VTC-E777", []string{"explain", "VTC-E777", "--json"}},
	} {
		r := cli(t, newEnv(t, c.dir), c.args...)
		if r.code != app.ExitUsage || r.stdout != "" {
			t.Fatalf("%v: exit %d, stdout %q", c.args, r.code, r.stdout)
		}
		if strings.Count(r.stderr, "\n") != 1 {
			t.Fatalf("%v: stderr is not one line:\n%s", c.args, r.stderr)
		}
		var got errorLine
		if err := json.Unmarshal([]byte(r.stderr), &got); err != nil {
			t.Fatalf("%v: %v\n%s", c.args, err, r.stderr)
		}
		if got.Schema != "shinsoku.error/1" || got.Code != c.code || got.Exit != app.ExitUsage || !strings.Contains(got.Message, c.message) || got.Cause == "" || got.Fix == "" {
			t.Errorf("%v: %+v", c.args, got)
		}
	}
}

func TestErrorsWithoutJSONKeepTheirHumanText(t *testing.T) {
	project := setup(t)
	for args, want := range map[string]string{
		"bogus":             "shinsoku: unknown command \"bogus\"\n(see shinsoku --help)\n",
		"ls --nope":         "shinsoku: flag provided but not defined: -nope (see shinsoku ls --help)\n(see shinsoku --help)\n",
		"ls --gate nope":    "shinsoku: no gate \"nope\" in the configuration: use one of check\n(see shinsoku --help)\n",
		"ls --json=false x": "shinsoku: ls takes no arguments (see shinsoku ls --help)\n(see shinsoku --help)\n",
	} {
		r := cli(t, newEnv(t, project), strings.Fields(args)...)
		if r.code != app.ExitUsage || r.stderr != want {
			t.Errorf("%s: exit %d\ngot  %q\nwant %q", args, r.code, r.stderr, want)
		}
	}
}

func TestExplainNamesATaskAndItsDecision(t *testing.T) {
	env := newEnv(t, setup(t))
	r := cli(t, env, "explain", "unit")
	want := "task unit\n  gate      check\n  run       test -f out/build.txt && echo unit ok\n  needs     build\n  next run  runs (full)\n  why       no selection narrows it, so the task runs whole\n  last pass none recorded on this machine\n"
	if r.code != app.ExitOK || r.stdout != want {
		t.Fatalf("exit %d\ngot  %q\nwant %q\n%s", r.code, r.stdout, want, r.stderr)
	}
	var got struct {
		Task     string   `json:"task"`
		Gate     string   `json:"gate"`
		Run      []string `json:"run"`
		Needs    []string `json:"needs"`
		Outcome  string   `json:"outcome"`
		Decision string   `json:"decision"`
		Reason   string   `json:"reason"`
	}
	r = cli(t, env, "explain", "unit", "--json")
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || got.Task != "unit" || got.Gate != "check" || len(got.Run) != 2 || got.Outcome != "runs" || got.Decision != "full" || got.Reason == "" {
		t.Fatalf("%v %+v\n%s", err, got, r.stdout)
	}
}

func TestExplainPrintsTheCauseAndFixOfACode(t *testing.T) {
	env := newEnv(t, t.TempDir())
	r := cli(t, env, "explain", "VTC-E010")
	if r.code != app.ExitOK || !strings.HasPrefix(r.stdout, "VTC-E010  exit 2\n  cause ") || !strings.Contains(r.stdout, "\n  fix   ") {
		t.Fatalf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	var all struct {
		Codes []struct {
			Code string `json:"code"`
			Exit int    `json:"exit"`
		} `json:"codes"`
	}
	r = cli(t, env, "explain", "--codes", "--json")
	if err := json.Unmarshal([]byte(r.stdout), &all); err != nil || len(all.Codes) < 10 || all.Codes[0].Code != "VTC-E001" {
		t.Fatalf("%v %+v\n%s", err, all, r.stdout)
	}
}
