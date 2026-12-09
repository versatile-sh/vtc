package app_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/split/gotest/impact"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

var impactModule = map[string]string{
	"go.mod":       "module example.com/im\n\ngo 1.21\n",
	"shinsoku.yml": "version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        select: gotest\n        split: {by: gotest, local: shards, target: 1h, flags: \"-count=1\"}\n",
	".gitignore":   ".shinsoku/\n",
	"a/a.go":       "package a\n\nfunc Hit() int { return 1 }\n",
	"a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestHit(t *testing.T) {\n\tif Hit() != 1 {\n\t\tt.Fatal(Hit())\n\t}\n}\n\nfunc TestMiss(t *testing.T) {\n\tif 2+2 != 4 {\n\t\tt.Fatal(\"math\")\n\t}\n}\n",
	"z/z.go":       "package z\n\nfunc Lone() int { return 3 }\n",
	"z/z_test.go":  "package z\n\nimport \"testing\"\n\nfunc TestZ(t *testing.T) {\n\tif 1+1 != 2 {\n\t\tt.Fatal(\"math\")\n\t}\n}\n",
	"b/b.go":       "package b\n\nfunc B() int { return 1 }\n",
	"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
}

func TestAnImpactMapNarrowsTrustedTestsAndStaysWholeOtherwise(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, impactModule)
	git(t, dir, "init", "-q", "-b", "main")
	commitChange(t, dir, "init")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	first := lastPassCLI(t, env)
	if first.code != app.ExitOK || first.report.Selection != nil {
		t.Fatalf("the first run records a pass and selects nothing: %d\n%s", first.code, first.out)
	}
	passPath := filepath.Join(dir, ".shinsoku", "passed", "check", "test.json")
	passBytes, err := os.ReadFile(passPath)
	if err != nil {
		t.Fatal(err)
	}
	var rec schema.Pass
	if err := json.Unmarshal(passBytes, &rec); err != nil {
		t.Fatal(err)
	}
	learned, err := impact.Learn(t.Context(), gotestsplit.CLI{Environ: env.Environ}, impact.LearnOptions{
		Root: dir, Dir: dir, Key: rec.Key, Files: rec.Files, Parallel: 4,
		Packages: []string{"example.com/im/a", "example.com/im/z", "example.com/im/b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mapPath := filepath.Join(dir, ".shinsoku", "impact", "check-test.json")
	if err := learned.Save(mapPath); err != nil {
		t.Fatal(err)
	}
	mapBytes, err := os.ReadFile(mapPath)
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{
		"a/a.go": "package a\n\nfunc Hit() int { return 2 - 1 }\n",
		"z/z.go": "package z\n\nfunc Lone() int { return 2 + 1 }\n",
	}
	original := map[string]string{"a/a.go": impactModule["a/a.go"], "z/z.go": impactModule["z/z.go"]}
	noteA, noteZ := "1 of 2 tests in example.com/im/a", "tests in example.com/im/z"
	reset := func() {
		t.Helper()
		writeFiles(t, dir, original)
		if err := os.WriteFile(passPath, passBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mapPath, mapBytes, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, dir, bodies)
	shadowed := lastPassCLI(t, env)
	if shadowed.code != app.ExitOK || strings.Contains(runsOf(shadowed), "-run ") || !strings.Contains(shadowed.out, "not trusted") || !strings.Contains(shadowed.out, noteA) || strings.Contains(shadowed.out, noteZ) {
		t.Fatalf("before the streak the run is whole and the note says what narrowing would do: %d\n%s\n%s", shadowed.code, runsOf(shadowed), shadowed.out)
	}
	reset()
	if sh := cli(t, env, "shadow", "--since", "main"); sh.code != app.ExitOK {
		t.Fatalf("shadow: %d\n%s%s", sh.code, sh.stdout, sh.stderr)
	}
	writeFiles(t, dir, bodies)
	narrowed := lastPassCLI(t, env)
	got := runsOf(narrowed)
	if narrowed.code != app.ExitOK || !commandHas(got, "example.com/im/a", "-run '^(TestHit)$'") || !runsWhole(got, "example.com/im/z") || strings.Contains(got, "example.com/im/b") {
		t.Fatalf("a trusted body-only change runs the covering test, and every test of a package whose changed function no learned test covers: %d\n%s\n%s", narrowed.code, got, narrowed.out)
	}
	if rule := stepRule(narrowed, "test"); !strings.Contains(rule, noteA) || strings.Contains(rule, noteZ) {
		t.Fatalf("selection rule %q, want the test count of a only", rule)
	}
	for _, c := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"files", func(m map[string]any) {
			files, _ := m["files"].(map[string]any)
			for k := range files {
				files[k] = "stale"
				return
			}
		}},
		{"go", func(m map[string]any) { m["go"] = "go1.0-stale" }},
		{"key", func(m map[string]any) { m["key"] = "stale-key" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			reset()
			var doc map[string]any
			if err := json.Unmarshal(mapBytes, &doc); err != nil {
				t.Fatal(err)
			}
			c.edit(doc)
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(mapPath, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, dir, bodies)
			stale := lastPassCLI(t, env)
			got := runsOf(stale)
			if stale.code != app.ExitOK || strings.Contains(got, "-run ") || !strings.Contains(got, "example.com/im/a") || !strings.Contains(got, "example.com/im/z") || strings.Contains(got, "example.com/im/b") || !strings.Contains(stale.out, "not the one learned") {
				t.Fatalf("a stale map runs the affected packages whole: %d\n%s\n%s", stale.code, got, stale.out)
			}
		})
	}
}

func runsOf(r lastPassRun) string {
	var out []string
	for _, s := range r.report.Steps {
		out = append(out, s.Run...)
	}
	return strings.Join(out, "\n")
}

func commandHas(commands, pkg, fragment string) bool {
	for _, c := range strings.Split(commands, "\n") {
		if strings.Contains(c, pkg) && strings.Contains(c, fragment) {
			return true
		}
	}
	return false
}

func runsWhole(commands, pkg string) bool {
	for _, c := range strings.Split(commands, "\n") {
		if strings.Contains(c, pkg) && !strings.Contains(c, "-run ") {
			return true
		}
	}
	return false
}

func stepRule(r lastPassRun, id string) string {
	if r.report.Selection == nil {
		return ""
	}
	for _, d := range r.report.Selection.Steps {
		if d.ID == id {
			return d.Rule
		}
	}
	return ""
}
