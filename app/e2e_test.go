package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/schema"
)

var tinyModule = map[string]string{
	"go.mod":       "module example.com/tiny\n\ngo 1.21\n",
	"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, target: 200ms, flags: \"-count=1\"}\n",
	".gitignore":   ".shinsoku/\n",
	"a/a.go":       "package a\n\nfunc Double(n int) int { return 2 * n }\n",
	"a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestDouble(t *testing.T) {\n\tif Double(2) != 4 {\n\t\tt.Fatal(Double(2))\n\t}\n}\n\nfunc TestTable(t *testing.T) {\n\tfor _, n := range []int{1, 2} {\n\t\tt.Run(\"n\", func(t *testing.T) {\n\t\t\tif Double(n) != n+n {\n\t\t\t\tt.Fatal(n)\n\t\t\t}\n\t\t})\n\t}\n}\n",
	"b/b_test.go":  "package b\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSlow(t *testing.T) { time.Sleep(400 * time.Millisecond) }\n\nfunc TestQuick(t *testing.T) {}\n",
	"c/c_test.go":  "package c\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {}\n\nfunc TestSkipped(t *testing.T) { t.Skip(\"not here\") }\n",
}

var selectModule = map[string]string{
	"go.mod":       "module example.com/sel\n\ngo 1.21\n",
	"shinsoku.yml": "version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    steps:\n      - id: vet\n        run: go vet ./...\n        inputs: [\"**/*.go\"]\n      - id: test\n        run: go test -count=1 ./...\n        select: {by: gotest, engine: golist}\n        split: {by: gotest, local: shards, target: 100ms, flags: \"-count=1\"}\n",
	".gitignore":   ".shinsoku/\n",
	"a/a.go":       "package a\n\nfunc A() int { return 1 }\n",
	"b/b.go":       "package b\n\nimport \"example.com/sel/a\"\n\nfunc B() int { return a.A() + 1 }\n",
	"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif B() != 2 {\n\t\tt.Fatal(B())\n\t}\n}\n",
	"c/c.go":       "package c\n\nfunc C() int { return 3 }\n",
	"c/c_test.go":  "package c\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {\n\tif C() != 3 {\n\t\tt.Fatal(C())\n\t}\n}\n",
}

func TestRealGoModuleSelectionEarnsTrustThroughShadow(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, selectModule)
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")
	git(t, dir, "switch", "-q", "-c", "leaf")
	writeFiles(t, dir, map[string]string{"c/c.go": "package c\n\nfunc C() int { return 1 + 2 }\n"})
	git(t, dir, "commit", "-q", "-am", "change the leaf")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")

	untrusted := cli(t, env, "run", "--since", "main")
	if untrusted.code != app.ExitOK || !strings.Contains(untrusted.stdout, "0 agreements in a row, trust needs 1") || !strings.Contains(untrusted.stdout, "gotest: 1 of 3 packages reached") {
		t.Fatalf("untrusted run: %d\n%s%s", untrusted.code, untrusted.stdout, untrusted.stderr)
	}
	shadowRun := cli(t, env, "shadow", "--since", "main")
	if shadowRun.code != app.ExitOK || !strings.Contains(shadowRun.stdout, "AGREE  test  selection narrowed, passed vs full passed") {
		t.Fatalf("shadow: %d\n%s%s", shadowRun.code, shadowRun.stdout, shadowRun.stderr)
	}
	status := cli(t, env, "shadow", "status")
	if !strings.Contains(status.stdout, "trusted at 1 agreements in a row") || !strings.Contains(status.stdout, "test       1      yes") {
		t.Fatalf("status:\n%s", status.stdout)
	}
	narrowed := runReport(t, cli(t, env, "run", "--since", "main", "--json"))
	var shards []string
	for _, s := range narrowed.Steps {
		if s.SplitOf == "test" {
			shards = append(shards, s.Run[0])
		}
	}
	if narrowed.Status != schema.StatusPassed || len(shards) != 1 || !strings.Contains(shards[0], "example.com/sel/c") || strings.Contains(strings.Join(shards, " "), "example.com/sel/b") {
		t.Fatalf("narrowed run %s: one shard of the reached package only, shards %v", narrowed.Status, shards)
	}
	for _, s := range narrowed.Steps {
		if s.ID == "test#check" {
			t.Fatalf("the completeness check judged the narrowed run against more than the selection: %+v", s)
		}
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRealGoModuleSplitRunMatchesTheSerialRun(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	dir := t.TempDir()
	for name, content := range tinyModule {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commitAll(t, dir, ".shinsoku/\n")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	serial := cli(t, env, "run", "--serial", "--label", "reference", "--json")
	if serial.code != app.ExitOK {
		t.Fatalf("serial: %d\n%s%s", serial.code, serial.stdout, serial.stderr)
	}
	ref := runReport(t, serial)
	times, err := os.ReadFile(filepath.Join(dir, ".shinsoku", "times", "test.json"))
	if err != nil || !strings.Contains(string(times), `"example.com/tiny/b TestSlow"`) {
		t.Fatalf("times after the serial run: %s %v", times, err)
	}
	plan := cli(t, env, "plan")
	if plan.code != app.ExitOK || !strings.Contains(plan.stdout, "test#02") || strings.Contains(plan.stdout, "UNBALANCED") {
		t.Fatalf("plan: %d\n%s%s", plan.code, plan.stdout, plan.stderr)
	}
	if v := cli(t, env, "verify"); v.code != app.ExitOK {
		t.Fatalf("verify: %d\n%s%s", v.code, v.stdout, v.stderr)
	}
	parallel := cli(t, env, "run", "--json")
	if parallel.code != app.ExitOK {
		t.Fatalf("parallel: %d\n%s%s", parallel.code, parallel.stdout, parallel.stderr)
	}
	par := runReport(t, parallel)
	if len(par.Steps) < 2 {
		t.Fatalf("parallel steps %+v: the step was not split", par.Steps)
	}
	log, err := os.ReadFile(filepath.Join(par.Dir, par.Steps[0].Log))
	if err != nil || !strings.Contains(string(log), "ok  \texample.com/tiny/") {
		t.Fatalf("shard log %q %v", log, err)
	}
	cmp := cli(t, env, "compare", ref.Name, par.Name)
	if cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "8 tests agree") {
		t.Fatalf("compare: %d\n%s%s", cmp.code, cmp.stdout, cmp.stderr)
	}
}
