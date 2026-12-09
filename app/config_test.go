package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func writeConfig(t *testing.T, dir, yml string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
}

type checkOut struct {
	Schema   string `json:"schema"`
	File     string `json:"file"`
	OK       bool   `json:"ok"`
	Gates    int    `json:"gates"`
	Steps    int    `json:"steps"`
	Problems []struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		Key     string `json:"key"`
		Message string `json:"message"`
		Fix     string `json:"fix"`
	} `json:"problems"`
}

func TestConfigCheckAcceptsAValidFile(t *testing.T) {
	dir := setup(t)
	r := cli(t, newEnv(t, dir), "config", "check", "--json")
	var out checkOut
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != app.ExitOK {
		t.Fatalf("exit %d: %v\n%s%s", r.code, err, r.stdout, r.stderr)
	}
	if !out.OK || out.Schema != "shinsoku.config.check/1" || out.Gates != 1 || out.Steps == 0 || len(out.Problems) != 0 {
		t.Fatalf("%+v", out)
	}
	if text := cli(t, newEnv(t, dir), "config", "check"); text.code != app.ExitOK || !strings.Contains(text.stdout, "shinsoku.yml: ok") {
		t.Fatalf("text: %d %s%s", text.code, text.stdout, text.stderr)
	}
}

func TestConfigCheckPrintsEveryProblemWithLineKeyAndFix(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "version: 1\ngates:\n  check:\n    stepz: []\n    steps:\n      - id: a\n        run: x\n        need: [b]\n")
	r := cli(t, newEnv(t, dir), "config", "check", "--json")
	var out checkOut
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatalf("%v\n%s", err, r.stdout)
	}
	if r.code != app.ExitUsage || out.OK || len(out.Problems) != 2 {
		t.Fatalf("exit %d %+v", r.code, out)
	}
	first, second := out.Problems[0], out.Problems[1]
	if first.Line != 4 || first.Key != "stepz" || first.Fix == "" || first.File != "shinsoku.yml" {
		t.Errorf("first %+v", first)
	}
	if second.Line != 8 || second.Key != "need" || !strings.Contains(second.Fix, "needs") {
		t.Errorf("second %+v", second)
	}
	if !strings.Contains(r.stderr, `"code":"VTC-E011"`) {
		t.Errorf("the error line is missing: %s", r.stderr)
	}
	text := cli(t, newEnv(t, dir), "config", "check")
	if text.code != app.ExitUsage || text.stdout != "" || !strings.Contains(text.stderr, "shinsoku.yml:4:") || !strings.Contains(text.stderr, "shinsoku.yml:8:") {
		t.Fatalf("text: %d %q %q", text.code, text.stdout, text.stderr)
	}
}

func TestConfigCheckNamesAnUnknownSplitterAndSelector(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "version: 1\ngates:\n  check:\n    steps:\n      - id: t\n        run: x\n        select: nope\n        split: {by: nada, shards: 2}\n")
	r := cli(t, newEnv(t, dir), "config", "check", "--json")
	var out checkOut
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != app.ExitUsage || len(out.Problems) != 2 {
		t.Fatalf("exit %d: %v\n%s%s", r.code, err, r.stdout, r.stderr)
	}
	keys := out.Problems[0].Key + " " + out.Problems[1].Key
	if !strings.Contains(keys, "gates.check.steps.t.split.by") || !strings.Contains(keys, "gates.check.steps.t.select.by") || !strings.Contains(out.Problems[0].Fix, "gotest") {
		t.Fatalf("%+v", out.Problems)
	}
}

func TestConfigCheckWithoutAFileIsTheNoConfigError(t *testing.T) {
	r := cli(t, newEnv(t, t.TempDir()), "config", "check", "--json")
	if r.code != app.ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "VTC-E010") {
		t.Fatalf("%d %q %q", r.code, r.stdout, r.stderr)
	}
}

func TestConfigRefusesAnUnknownSubcommand(t *testing.T) {
	for _, args := range [][]string{{"config"}, {"config", "fix"}, {"config", "check", "extra"}} {
		if r := cli(t, newEnv(t, t.TempDir()), args...); r.code != app.ExitUsage || !strings.Contains(r.stderr, "VTC-E003") && !strings.Contains(r.stderr, "check or schema") {
			t.Errorf("%v: %d %s", args, r.code, r.stderr)
		}
	}
}

func TestPublishedSchemaIsTheOneTheBinaryPrints(t *testing.T) {
	r := cli(t, newEnv(t, t.TempDir()), "config", "schema")
	if r.code != app.ExitOK {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}
	golden := filepath.Join("..", "docs", "shinsoku.schema.json")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, []byte(r.stdout), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if r.stdout != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Fatalf("docs/shinsoku.schema.json is stale: regenerate it with UPDATE_GOLDEN=1 or shinsoku config schema > docs/shinsoku.schema.json")
	}
}

func TestInitWritesTheSchemaModelineAndAFileThatChecks(t *testing.T) {
	dir := t.TempDir()
	env := newEnv(t, dir)
	if r := cli(t, env, "init"); r.code != app.ExitOK {
		t.Fatalf("init: %d %s", r.code, r.stderr)
	}
	data, err := os.ReadFile(filepath.Join(dir, "shinsoku.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "# yaml-language-server: $schema=https://raw.githubusercontent.com/versatile-sh/vtc/main/docs/shinsoku.schema.json\n") {
		t.Fatalf("no modeline:\n%s", data)
	}
	if r := cli(t, env, "config", "check"); r.code != app.ExitOK {
		t.Fatalf("check: %d %s%s", r.code, r.stdout, r.stderr)
	}
}
