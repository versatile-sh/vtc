package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

type configReports struct {
	env               app.Env
	junit, json, html string
}

func reportsEnv(t *testing.T, version string) configReports {
	t.Helper()
	env := playwrightEnv(t, "CI=")
	r := configReports{env: env, junit: filepath.Join(env.Dir, "out", "j.xml"), json: filepath.Join(env.Dir, "out", "r.json"), html: filepath.Join(env.Dir, "playwright-report", "index.html")}
	told, err := json.Marshal([]map[string]string{{"name": "junit", "path": r.junit}, {"name": "json", "path": r.json}, {"name": "html", "path": r.html}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join("..", "internal", "split", "playwright", "testdata", "list-serial.json"))
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(t.TempDir(), "list.json")
	r.write(t, list, strings.ReplaceAll(string(raw), `"version": "1.56.1"`, `"version": "`+version+`"`))
	r.write(t, filepath.Join(env.Dir, "node_modules", "@playwright", "test", "package.json"), `{"version": "`+version+`"}`)
	r.env = withEnv(env, "FAKE_REPORTS="+string(told), "FAKE_LIST="+list)
	return r
}

func (configReports) write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r configReports) leaveOldOnes(t *testing.T) {
	t.Helper()
	for _, p := range []string{r.junit, r.json, r.html} {
		r.write(t, p, "of an earlier run")
	}
}

func (r configReports) left(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for name, p := range map[string]string{"junit": r.junit, "json": r.json, "html": r.html} {
		if raw, err := os.ReadFile(p); err == nil {
			out[name] = string(raw)
		}
	}
	return out
}

func TestASplitLeavesNoReportOfTheConfigThatIsPartialOrOld(t *testing.T) {
	for _, version := range []string{"1.56.1", "1.65.2"} {
		r := reportsEnv(t, version)
		r.leaveOldOnes(t)
		if plan := cli(t, r.env, "plan"); plan.code != app.ExitOK || len(r.left(t)) != 3 {
			t.Fatalf("%s: a plan runs nothing and removes nothing: %d, left %v", version, plan.code, r.left(t))
		}
		run := cli(t, r.env, "run")
		if run.code != app.ExitOK || !strings.Contains(run.stdout, "the junit and json and html report of the config is not written") {
			t.Fatalf("%s: %d\n%s%s", version, run.code, run.stdout, run.stderr)
		}
		if left := r.left(t); len(left) != 0 {
			t.Fatalf("%s: after a split the config's places hold %v", version, left)
		}
		r.leaveOldOnes(t)
		if plan := cli(t, r.env, "playwright", "plan", "e2e", "--shards", "2"); plan.code != app.ExitOK || len(r.left(t)) != 3 {
			t.Fatalf("%s: %d, left %v", version, plan.code, r.left(t))
		}
		shard := cli(t, r.env, "playwright", "test", "--shard", "0")
		if shard.code != app.ExitOK || !strings.Contains(shard.stdout, "playwright check writes the whole suite with --junit") || len(r.left(t)) != 0 {
			t.Fatalf("%s: %d, left %v\n%s%s", version, shard.code, r.left(t), shard.stdout, shard.stderr)
		}
	}
}

func TestAnUnsplitRunLeavesTheReportsOfTheConfig(t *testing.T) {
	r := reportsEnv(t, "1.65.2")
	r.leaveOldOnes(t)
	if run := cli(t, r.env, "run", "--serial"); run.code != app.ExitOK || strings.Contains(run.stdout, "not written") {
		t.Fatalf("serial: %d\n%s%s", run.code, run.stdout, run.stderr)
	}
	left := r.left(t)
	if !strings.Contains(left["json"], `"suites"`) || left["html"] == "" || left["junit"] == "" {
		t.Fatalf("Playwright writes its HTML and JUnit itself, and the JSON is copied: %v", left)
	}
	r.leaveOldOnes(t)
	if plan := cli(t, r.env, "playwright", "plan", "e2e", "--shards", "1"); plan.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", plan.code, plan.stdout, plan.stderr)
	}
	if one := cli(t, r.env, "playwright", "test", "--shard", "0"); one.code != app.ExitOK || strings.Contains(one.stdout, "not written") {
		t.Fatalf("the only shard: %d\n%s%s", one.code, one.stdout, one.stderr)
	}
	if left := r.left(t); !strings.Contains(left["json"], `"suites"`) || !strings.Contains(left["junit"], "<testsuites") {
		t.Fatalf("the only shard holds the whole suite, and left %v", left)
	}
	old := reportsEnv(t, "1.56.1")
	old.leaveOldOnes(t)
	if run := cli(t, old.env, "run", "--serial"); run.code != app.ExitOK || !strings.Contains(run.stdout, "reports  e2e  the junit and json and html report of the config is not written") || len(old.left(t)) != 0 {
		t.Fatalf("before 1.63 the reporters of the config are replaced: %d, left %v\n%s%s", run.code, old.left(t), run.stdout, run.stderr)
	}
}
