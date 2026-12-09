package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func TestJSONDocumentShapesMatchTheGolden(t *testing.T) {
	r := cli(t, newEnv(t, t.TempDir()), "schema")
	if r.code != app.ExitOK {
		t.Fatalf("exit %d\n%s", r.code, r.stderr)
	}
	golden := filepath.Join("testdata", "schema.golden")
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
		t.Fatalf("a JSON document changed shape: bump its version in documents() when a key is renamed, removed or retyped, then regenerate with UPDATE_GOLDEN=1\ngot:\n%s", r.stdout)
	}
}

func TestSchemaJSONListsEveryDocumentOnce(t *testing.T) {
	r := cli(t, newEnv(t, t.TempDir()), "schema", "--json")
	var got struct {
		Documents []struct {
			Name    string `json:"name"`
			Version int    `json:"version"`
			Fields  []struct {
				Path string `json:"path"`
				Type string `json:"type"`
			} `json:"fields"`
		} `json:"documents"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || r.code != app.ExitOK {
		t.Fatalf("exit %d: %v\n%s%s", r.code, err, r.stdout, r.stderr)
	}
	seen := map[string]bool{}
	for _, d := range got.Documents {
		if seen[d.Name] || d.Version < 1 || len(d.Fields) == 0 {
			t.Errorf("document %+v: duplicate, unversioned or empty", d)
		}
		seen[d.Name] = true
	}
	for _, name := range []string{"shinsoku.error", "shinsoku.report", "shinsoku.plan", "shinsoku.ls", "shinsoku.check", "shinsoku.verify", "shinsoku.inputs", "shinsoku.shardplan", "shinsoku.explain.task"} {
		if !seen[name] {
			t.Errorf("%s is not listed", name)
		}
	}
	one := cli(t, newEnv(t, t.TempDir()), "schema", "check")
	if one.code != app.ExitOK || !strings.HasPrefix(one.stdout, "shinsoku.check/1  check --json\n  .schema string\n") {
		t.Fatalf("exit %d\n%s%s", one.code, one.stdout, one.stderr)
	}
}

func TestVerifyAndInputsPrintVersionedJSON(t *testing.T) {
	env := newEnv(t, setup(t))
	var v struct {
		Schema  string            `json:"schema"`
		Gate    string            `json:"gate"`
		Verdict string            `json:"verdict"`
		Steps   []json.RawMessage `json:"steps"`
	}
	r := cli(t, env, "verify", "--json")
	if err := json.Unmarshal([]byte(r.stdout), &v); err != nil || r.code != app.ExitOK || v.Schema != "shinsoku.verify/1" || v.Gate != "check" || v.Verdict != "ok" || v.Steps == nil {
		t.Fatalf("exit %d: %v %+v\n%s%s", r.code, err, v, r.stdout, r.stderr)
	}
	var in struct {
		Schema string   `json:"schema"`
		Task   string   `json:"task"`
		Files  []string `json:"files"`
		Env    []string `json:"env"`
	}
	dir := t.TempDir()
	for name, text := range map[string]string{"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: unit\n        run: echo ok\n        inputs: [\"*.txt\"]\n", "a.txt": "a\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env = newEnv(t, dir)
	r = cli(t, env, "inputs", "unit", "--json")
	if err := json.Unmarshal([]byte(r.stdout), &in); err != nil || r.code != app.ExitOK || in.Schema != "shinsoku.inputs/1" || in.Task != "unit" || strings.Join(in.Files, ",") != "a.txt,shinsoku.yml" || in.Env == nil {
		t.Fatalf("exit %d: %v %+v\n%s%s", r.code, err, in, r.stdout, r.stderr)
	}
	if r := cli(t, env, "inputs", "unit", "--json", "--format", "turbo"); r.code != app.ExitUsage {
		t.Fatalf("--json with --format: exit %d\n%s", r.code, r.stderr)
	}
}
