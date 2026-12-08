package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/schema"
)

var lastPassModule = map[string]string{
	"go.mod":            "module example.com/lp\n\ngo 1.21\n",
	"shinsoku.yml":      "version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    steps:\n      - id: vet\n        run: go vet ./...\n      - id: test\n        run: go test -count=1 ./...\n        select: gotest\n        split: {by: gotest, target: 50ms, flags: \"-count=1\"}\n",
	".gitignore":        ".shinsoku/\n",
	"lp.go":             "package lp\n",
	"fixtures/data.txt": "ok\n",
	"a/a.go":            "package a\n\nfunc A() int { return 1 }\n",
	"a/a_test.go":       "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal(A())\n\t}\n}\n",
	"b/b.go":            "package b\n\nimport \"example.com/lp/a\"\n\nfunc B() int { return a.A() + 1 }\n",
	"b/b_test.go":       "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif B() != 2 {\n\t\tt.Fatal(B())\n\t}\n}\n",
	"c/c.go":            "package c\n\nfunc C() int { return 3 }\n",
	"c/c_test.go":       "package c\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestFixture(t *testing.T) {\n\tdata, err := os.ReadFile(\"../fixtures/data.txt\")\n\tif err != nil || string(data) != \"ok\\n\" {\n\t\tt.Fatalf(\"fixture %q %v\", data, err)\n\t}\n}\n",
}

type lastPassRun struct {
	code       int
	report     runJSON
	packages   []string
	unaffected []string
	test       string
	out        string
}

func lastPassCLI(t *testing.T, env app.Env, args ...string) lastPassRun {
	t.Helper()
	r := cli(t, env, append([]string{"run", "--json"}, args...)...)
	rep := runReport(t, r)
	out := lastPassRun{code: r.code, report: rep, out: r.stdout + r.stderr}
	for _, s := range rep.Steps {
		if s.SplitOf == "test" && !strings.HasSuffix(s.ID, "#check") {
			for _, f := range strings.Fields(s.Run[0]) {
				if strings.HasPrefix(f, "example.com/lp") {
					out.packages = append(out.packages, f)
				}
			}
		}
		if s.ID == "test" {
			out.test = string(s.Status)
		}
	}
	slices.Sort(out.packages)
	if rep.Selection != nil {
		for _, d := range rep.Selection.Steps {
			if d.ID == "test" {
				out.unaffected = d.Unaffected
			}
		}
	}
	return out
}

func lp(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "example.com/lp" + n
	}
	return out
}

func TestATrustedGoTestTaskRunsOnlyWhatChangedSinceItsLastPass(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, lastPassModule)
	git(t, dir, "init", "-q", "-b", "main")
	commitChange(t, dir, "init")
	git(t, dir, "switch", "-q", "-c", "leaf")
	writeFiles(t, dir, map[string]string{"c/c.go": "package c\n\nfunc C() int { return 1 + 2 }\n"})
	commitChange(t, dir, "change c")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	if sh := cli(t, env, "shadow", "--since", "main"); sh.code != app.ExitOK || !strings.Contains(sh.stdout, "AGREE  test  selection narrowed") {
		t.Fatalf("shadow: %d\n%s%s", sh.code, sh.stdout, sh.stderr)
	}
	all := lp("", "/a", "/b", "/c")

	first := lastPassCLI(t, env)
	if first.code != app.ExitOK || first.report.Selection != nil || !slices.Equal(first.packages, all) {
		t.Fatalf("with no last pass every package runs and the run selects nothing: %d %v %+v\n%s", first.code, first.packages, first.report.Selection, first.out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".shinsoku", "passed", "check", "test.json")); err != nil {
		t.Fatalf("the full pass was not recorded: %v", err)
	}

	same := lastPassCLI(t, env)
	if same.code != app.ExitOK || same.test != string(schema.StatusUnaffected) || len(same.packages) != 0 || same.report.Selection == nil || same.report.Selection.Since != schema.LastPass {
		t.Fatalf("nothing changed: the task is unaffected, never passed: %d %q %v\n%s", same.code, same.test, same.packages, same.out)
	}
	serial := cli(t, env, "run", "--serial", "--json")
	if serial.code != app.ExitOK {
		t.Fatalf("serial: %d\n%s", serial.code, serial.stderr)
	}
	ref := runReport(t, serial).Name
	if proof := cli(t, env, "compare"); proof.code != app.ExitOK || !strings.Contains(proof.stdout, "with "+first.report.Name) {
		t.Fatalf("compare takes the full parallel run, never the narrowed one: %d\n%s%s", proof.code, proof.stdout, proof.stderr)
	}
	if named := cli(t, env, "compare", ref, same.report.Name); named.code != app.ExitFail || !strings.Contains(named.stdout, "DIFF") {
		t.Fatalf("a narrowed run named in compare differs from the full one: %d\n%s%s", named.code, named.stdout, named.stderr)
	}

	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nfunc A() int { return 2 - 1 }\n"})
	leaf := lastPassCLI(t, env)
	if leaf.code != app.ExitOK || !slices.Equal(leaf.packages, lp("/a", "/b")) || !slices.Equal(leaf.unaffected, lp("", "/c")) {
		t.Fatalf("an edit in a leaf runs it and its importers, the rest is unaffected: %d %v %v\n%s", leaf.code, leaf.packages, leaf.unaffected, leaf.out)
	}
	if text := cli(t, env, "report", leaf.report.Name); !strings.Contains(text.stdout, "UNAFFECTED test: 2 packages, not run and not passed: example.com/lp example.com/lp/c") {
		t.Fatalf("report:\n%s", text.stdout)
	}

	writeFiles(t, dir, map[string]string{"a/a_test.go": lastPassModule["a/a_test.go"] + "\nfunc TestMore(t *testing.T) {}\n"})
	if tests := lastPassCLI(t, env); tests.code != app.ExitOK || !slices.Equal(tests.packages, lp("/a")) {
		t.Fatalf("an edit in an imported package's test file runs that package only: %d %v\n%s", tests.code, tests.packages, tests.out)
	}

	writeFiles(t, dir, map[string]string{"d/d.go": "package d\n", "d/d_test.go": "package d\n\nimport \"testing\"\n\nfunc TestD(t *testing.T) {}\n"})
	if fresh := lastPassCLI(t, env); fresh.code != app.ExitOK || !slices.Equal(fresh.packages, lp("/d")) {
		t.Fatalf("a new package runs: %d %v\n%s", fresh.code, fresh.packages, fresh.out)
	}

	writeFiles(t, dir, map[string]string{"fixtures/data.txt": "broken\n"})
	broken := lastPassCLI(t, env)
	if broken.code != app.ExitFail || !slices.Equal(broken.packages, lp("", "/a", "/b", "/c", "/d")) || !strings.Contains(broken.out, "fixtures/data.txt is no Go file of a package folder") {
		t.Fatalf("an edit to a fixture at the root runs every package and its failure shows: %d %v\n%s", broken.code, broken.packages, broken.out)
	}
	writeFiles(t, dir, map[string]string{"fixtures/data.txt": "ok\n"})
	if back := lastPassCLI(t, env); back.code != app.ExitOK || back.test != string(schema.StatusUnaffected) {
		t.Fatalf("a failed run keeps the last pass, so the tree it passed on is unaffected: %d %q\n%s", back.code, back.test, back.out)
	}

	whole := lastPassCLI(t, env, "--all")
	if whole.code != app.ExitOK || whole.report.Selection != nil || len(whole.packages) != 5 {
		t.Fatalf("--all runs every package and selects nothing: %d %v\n%s", whole.code, whole.packages, whole.out)
	}
	if both := cli(t, env, "run", "--all", "--affected"); both.code != app.ExitUsage {
		t.Fatalf("--all --affected: %d\n%s", both.code, both.stderr)
	}

	envChanged := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=-tags=lp", "GOWORK=off")
	if tagged := lastPassCLI(t, envChanged); tagged.code != app.ExitOK || len(tagged.packages) != 5 || !strings.Contains(tagged.out, "the environment or the go toolchain changed") {
		t.Fatalf("a GOFLAGS change runs every package: %d %v\n%s", tagged.code, tagged.packages, tagged.out)
	}

	writeFiles(t, dir, map[string]string{"shinsoku.yml": "version: 1\naffected: false\n" + strings.TrimPrefix(lastPassModule["shinsoku.yml"], "version: 1\n")})
	commitChange(t, dir, "turn the default off")
	if off := lastPassCLI(t, env); off.code != app.ExitOK || off.report.Selection != nil || len(off.packages) != 5 {
		t.Fatalf("affected: false runs every package: %d %v\n%s", off.code, off.packages, off.out)
	}
}

var hiddenFailureModule = map[string]string{
	"go.mod":           "module example.com/hf\n\ngo 1.21\n",
	"shinsoku.yml":     "version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    always: [local.conf]\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        select: gotest\n        split: {by: gotest, target: 50ms, flags: \"-count=1\"}\n",
	".gitignore":       ".shinsoku/\ngen/\nlocal.conf\n",
	"local.conf":       "ok\n",
	"gen/gen.go":       "package gen\n\nfunc V() int { return 1 }\n",
	"a/a.go":           "package a\n\nimport \"example.com/hf/gen\"\n\nfunc A() int { return gen.V() }\n",
	"a/a_test.go":      "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal(A())\n\t}\n}\n",
	"a/testdata/x.txt": "ok\n",
	"c/c.go":           "package c\n",
	"c/c_test.go":      "package c\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestCrossTestdata(t *testing.T) {\n\tb, _ := os.ReadFile(\"../a/testdata/x.txt\")\n\tif string(b) != \"ok\\n\" {\n\t\tt.Fatalf(\"%q\", b)\n\t}\n}\n",
	"e/e.go":           "package e\n",
	"s/shared.go":      "package l\n\nfunc L() int { return 1 }\n",
	"l/l_test.go":      "package l\n\nimport \"testing\"\n\nfunc TestL(t *testing.T) {\n\tif L() != 1 {\n\t\tt.Fatal(L())\n\t}\n}\n",
	"m/m.go":           "package m\n\nimport _ \"embed\"\n\n//go:embed sub/x.go\nvar Src string\n",
	"m/sub/x.go":       "package sub\n\nconst X = 1\n",
	"m/m_test.go":      "package m\n\nimport (\n\t\"strings\"\n\t\"testing\"\n)\n\nfunc TestEmbed(t *testing.T) {\n\tif !strings.Contains(Src, \"X = 1\") {\n\t\tt.Fatal(Src)\n\t}\n}\n",
	"e/e_test.go":      "package e\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestLocalConf(t *testing.T) {\n\tb, _ := os.ReadFile(\"../local.conf\")\n\tif string(b) != \"ok\\n\" {\n\t\tt.Fatalf(\"%q\", b)\n\t}\n}\n",
}

func TestABareRunNeverPassesWhereRunAllFails(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, hiddenFailureModule)
	if err := os.Symlink("../s/shared.go", filepath.Join(dir, "l", "shared.go")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "init")
	git(t, dir, "switch", "-q", "-c", "leaf")
	writeFiles(t, dir, map[string]string{"c/c.go": "package c\n\nfunc C() int { return 3 }\n"})
	commitChange(t, dir, "change c")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	if sh := cli(t, env, "shadow", "--since", "main"); !strings.Contains(sh.stdout, "AGREE  test  selection narrowed") {
		t.Fatalf("shadow: %d\n%s%s", sh.code, sh.stdout, sh.stderr)
	}
	if first := cli(t, env, "run"); first.code != app.ExitOK {
		t.Fatalf("first run: %d\n%s", first.code, first.stderr)
	}
	for _, c := range []struct {
		name, file, broken string
	}{
		{"a Go file in an ignored folder, imported by a", "gen/gen.go", "package gen\n\nfunc V() int { return 2 }\n"},
		{"the testdata of a, read by the test of c", "a/testdata/x.txt", "broken\n"},
		{"an ignored file named in always, read by the test of e", "local.conf", "broken\n"},
		{"the target of a symlinked Go file of l", "s/shared.go", "package l\n\nfunc L() int { return 2 }\n"},
		{"a Go file of package m/sub, embedded by m", "m/sub/x.go", "package sub\n\nconst X = 2\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			writeFiles(t, dir, map[string]string{c.file: c.broken})
			for i := range 2 {
				if bare := cli(t, env, "run"); bare.code != app.ExitFail {
					t.Fatalf("bare run %d passed where run --all fails: %d\n%s%s", i+1, bare.code, bare.stdout, bare.stderr)
				}
			}
			if all := cli(t, env, "run", "--all"); all.code != app.ExitFail {
				t.Fatalf("run --all: %d", all.code)
			}
			writeFiles(t, dir, map[string]string{c.file: hiddenFailureModule[c.file]})
			if fixed := cli(t, env, "run", "--all"); fixed.code != app.ExitOK {
				t.Fatalf("restored: %d\n%s", fixed.code, fixed.stderr)
			}
		})
	}
}
