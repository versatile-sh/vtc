package impact_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/gotest/impact"
)

func TestLearningSeesTheBranchesTheStepsTestFlagsTake(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod": "module example.com/s\n\ngo 1.24\n",
		"s.go":   "package s\n\nfunc ShortPath() int { return 2 }\n\nfunc LongPath() int { return 3 }\n",
		"s_test.go": "package s\n\nimport \"testing\"\n\n" +
			"func TestShortBranch(t *testing.T) {\n\tif testing.Short() {\n\t\tif ShortPath() != 2 {\n\t\t\tt.Fatal(\"short\")\n\t\t}\n\t\treturn\n\t}\n\tif LongPath() != 3 {\n\t\tt.Fatal(\"long\")\n\t}\n}\n\n" +
			"func TestShortPlain(t *testing.T) {\n\tif ShortPath() != 2 {\n\t\tt.Fatal(\"plain\")\n\t}\n}\n",
	})
	m, err := impact.Learn(t.Context(), goRun{env: toolEnv}, impact.LearnOptions{
		Root: root, Dir: root, Packages: []string{"example.com/s"}, Flags: gotest.CompileFlags("-short -count=1"),
		TestFlags: gotest.BinaryFlags("-short -count=1"), Env: toolEnv, Key: "short", Files: digests(t, root), Twice: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := copyTree(t, root)
	rewrite(t, dir, "s.go", "func ShortPath() int { return 2 }", "func ShortPath() int { return 20 }")
	exactly(t, m.Select(dir, []string{"s.go"}, []string{"example.com/s"})["example.com/s"], "TestShortBranch", "TestShortPlain")
	dir = copyTree(t, root)
	rewrite(t, dir, "s.go", "func LongPath() int { return 3 }", "func LongPath() int { return 30 }")
	allOf(t, m.Select(dir, []string{"s.go"}, []string{"example.com/s"})["example.com/s"])
}

func TestLearningSeesTheTestFlagsOfGOFLAGS(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod": "module example.com/s\n\ngo 1.24\n",
		"s.go":   "package s\n\nfunc ShortPath() int { return 2 }\n\nfunc LongPath() int { return 3 }\n",
		"s_test.go": "package s\n\nimport \"testing\"\n\n" +
			"func TestShortBranch(t *testing.T) {\n\tif testing.Short() {\n\t\tif ShortPath() != 2 {\n\t\t\tt.Fatal(\"short\")\n\t\t}\n\t\treturn\n\t}\n\tif LongPath() != 3 {\n\t\tt.Fatal(\"long\")\n\t}\n}\n\n" +
			"func TestShortPlain(t *testing.T) {\n\tif ShortPath() != 2 {\n\t\tt.Fatal(\"plain\")\n\t}\n}\n",
	})
	goenv := filepath.Join(t.TempDir(), "go.env")
	if err := os.WriteFile(goenv, []byte("GOFLAGS=-short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, extra := range map[string][]string{
		"step env":  {"GOFLAGS=-short"},
		"go env -w": {"GOENV=" + goenv},
	} {
		t.Run(name, func(t *testing.T) {
			env := append(slices.Clone(toolEnv), extra...)
			m, err := impact.Learn(t.Context(), goRun{env: env}, impact.LearnOptions{
				Root: root, Dir: root, Packages: []string{"example.com/s"}, Flags: gotest.CompileFlags(""),
				TestFlags: gotest.BinaryFlags(""), Env: env, Key: "goflags", Files: digests(t, root), Twice: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			dir := copyTree(t, root)
			rewrite(t, dir, "s.go", "func ShortPath() int { return 2 }", "func ShortPath() int { return 20 }")
			exactly(t, m.Select(dir, []string{"s.go"}, []string{"example.com/s"})["example.com/s"], "TestShortBranch", "TestShortPlain")
		})
	}
}

func TestAPackageBuiltWithADependencyThatStartsAProcessIsOpaque(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod":           "module example.com/r\n\ngo 1.24\n\nrequire example.com/reexec v0.0.0\n\nreplace example.com/reexec => ./reexec\n",
		"reexec/go.mod":    "module example.com/reexec\n\ngo 1.24\n",
		"reexec/reexec.go": "package reexec\n\nimport \"syscall\"\n\nfunc Again(path string) error { return syscall.Exec(path, []string{path}, nil) }\n",
		"plain/plain.go":   "package plain\n\nfunc Plain() int { return 1 }\n",
		"plain/plain_test.go": "package plain\n\nimport \"testing\"\n\n" +
			"func TestPlain(t *testing.T) {\n\tif Plain() != 1 {\n\t\tt.Fatal(\"plain\")\n\t}\n}\n",
		"uses/uses.go": "package uses\n\nimport \"example.com/reexec\"\n\nvar _ = reexec.Again\n\nfunc U() int { return 1 }\n",
		"uses/uses_test.go": "package uses\n\nimport \"testing\"\n\n" +
			"func TestU(t *testing.T) {\n\tif U() != 1 {\n\t\tt.Fatal(\"u\")\n\t}\n}\n",
	})
	pkgs := []string{"example.com/r/plain", "example.com/r/uses"}
	m, err := impact.Learn(t.Context(), goRun{env: toolEnv}, impact.LearnOptions{
		Root: root, Dir: root, Packages: pkgs, Env: toolEnv, Key: "dep", Files: digests(t, root),
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := copyTree(t, root)
	rewrite(t, dir, "plain/plain.go", "func Plain() int { return 1 }", "func Plain() int { return 10 }")
	picks := m.Select(dir, []string{"plain/plain.go"}, pkgs)
	exactly(t, picks["example.com/r/plain"], "TestPlain")
	got := picks["example.com/r/uses"]
	allOf(t, got)
	if want := "depends on example.com/reexec, which starts a process"; !strings.Contains(got.Reason, want) {
		t.Fatalf("reason %q, want %q", got.Reason, want)
	}
}

func TestATestThatSkipsWhileLearningIsAlwaysSelected(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod": "module example.com/k\n\ngo 1.24\n",
		"k.go":   "package k\n\nfunc CoverSkipped() int { return 1 }\n\nfunc Plain() int { return 2 }\n",
		"k_test.go": "package k\n\nimport \"testing\"\n\n" +
			"func TestUnderCoverageSkips(t *testing.T) {\n\tif testing.CoverMode() != \"\" {\n\t\tt.Skip(\"slow under coverage\")\n\t}\n\tif CoverSkipped() != 1 {\n\t\tt.Fatal(\"cover\")\n\t}\n}\n\n" +
			"func TestSubtestSkips(t *testing.T) {\n\tt.Run(\"sub\", func(t *testing.T) {\n\t\tif testing.CoverMode() != \"\" {\n\t\t\tt.Skip(\"slow under coverage\")\n\t\t}\n\t\tif CoverSkipped() != 1 {\n\t\t\tt.Fatal(\"sub\")\n\t\t}\n\t})\n}\n\n" +
			"func TestCoverPlain(t *testing.T) {\n\tif CoverSkipped() != 1 {\n\t\tt.Fatal(\"plain\")\n\t}\n}\n\n" +
			"func TestPlain(t *testing.T) {\n\tif Plain() != 2 {\n\t\tt.Fatal(\"plain\")\n\t}\n}\n",
	})
	m, err := impact.Learn(t.Context(), goRun{env: toolEnv}, impact.LearnOptions{
		Root: root, Dir: root, Packages: []string{"example.com/k"}, Env: toolEnv, Key: "skip", Files: digests(t, root), Twice: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := copyTree(t, root)
	rewrite(t, dir, "k.go", "func CoverSkipped() int { return 1 }", "func CoverSkipped() int { return 10 }")
	exactly(t, m.Select(dir, []string{"k.go"}, []string{"example.com/k"})["example.com/k"], "TestCoverPlain", "TestSubtestSkips", "TestUnderCoverageSkips")
	dir = copyTree(t, root)
	rewrite(t, dir, "k.go", "func Plain() int { return 2 }", "func Plain() int { return 20 }")
	exactly(t, m.Select(dir, []string{"k.go"}, []string{"example.com/k"})["example.com/k"], "TestPlain", "TestSubtestSkips", "TestUnderCoverageSkips")
}

func TestAPackageWhoseTestsCanRunCodeInAChildProcessIsOpaque(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod":         "module example.com/c\n\ngo 1.24\n",
		"plain/plain.go": "package plain\n\nfunc Plain() int { return 1 }\n",
		"plain/plain_test.go": "package plain\n\nimport \"testing\"\n\n" +
			"func TestPlain(t *testing.T) {\n\tif Plain() != 1 {\n\t\tt.Fatal(\"plain\")\n\t}\n}\n",
		"self/self.go": "package self\n\nfunc Child() int { return 4 }\n",
		"self/self_test.go": "package self\n\nimport (\n\tstdos \"os\"\n\t\"testing\"\n)\n\n" +
			"func TestMain(m *testing.M) {\n\tif stdos.Getenv(\"SELF_CHILD\") == \"1\" {\n\t\tstdos.Exit(Child())\n\t}\n\tstdos.Exit(m.Run())\n}\n\n" +
			"func TestChildProcess(t *testing.T) {\n\tp, err := stdos.StartProcess(stdos.Args[0], []string{stdos.Args[0], \"-test.run=^$\"}, &stdos.ProcAttr{Env: append(stdos.Environ(), \"SELF_CHILD=1\"), Files: []*stdos.File{nil, stdos.Stdout, stdos.Stderr}})\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\tst, err := p.Wait()\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\tif st.ExitCode() != 4 {\n\t\tt.Fatalf(\"child %d\", st.ExitCode())\n\t}\n}\n\n" +
			"func TestChildPlain(t *testing.T) {\n\tif Child() != 4 {\n\t\tt.Fatal(\"plain\")\n\t}\n}\n",
		"runner/runner.go":   "package runner\n\nimport \"os/exec\"\n\nfunc Run(name string) error { return exec.Command(name).Run() }\n",
		"viaexec/viaexec.go": "package viaexec\n\nfunc V() int { return 1 }\n",
		"viaexec/viaexec_test.go": "package viaexec\n\nimport (\n\t\"testing\"\n\n\t\"example.com/c/runner\"\n)\n\n" +
			"var _ = runner.Run\n\nfunc TestV(t *testing.T) {\n\tif V() != 1 {\n\t\tt.Fatal(\"v\")\n\t}\n}\n",
		"spawner/spawner.go":   "package spawner\n\nimport \"os\"\n\nfunc Start(name string) (*os.Process, error) {\n\treturn os.StartProcess(name, []string{name}, &os.ProcAttr{})\n}\n",
		"viaspawn/viaspawn.go": "package viaspawn\n\nimport \"example.com/c/spawner\"\n\nvar _ = spawner.Start\n\nfunc W() int { return 1 }\n",
		"viaspawn/viaspawn_test.go": "package viaspawn\n\nimport \"testing\"\n\n" +
			"func TestW(t *testing.T) {\n\tif W() != 1 {\n\t\tt.Fatal(\"w\")\n\t}\n}\n",
	})
	pkgs := []string{"example.com/c/plain", "example.com/c/self", "example.com/c/viaexec", "example.com/c/viaspawn"}
	m, err := impact.Learn(t.Context(), goRun{env: toolEnv}, impact.LearnOptions{
		Root: root, Dir: root, Packages: pkgs, Env: toolEnv, Key: "child", Files: digests(t, root),
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := copyTree(t, root)
	rewrite(t, dir, "plain/plain.go", "func Plain() int { return 1 }", "func Plain() int { return 10 }")
	got := m.Select(dir, []string{"plain/plain.go"}, pkgs)
	exactly(t, got["example.com/c/plain"], "TestPlain")
	for pkg, why := range map[string]string{
		"example.com/c/self":     "starts a process",
		"example.com/c/viaexec":  "depends on os/exec",
		"example.com/c/viaspawn": "depends on example.com/c/spawner, which starts a process",
	} {
		allOf(t, got[pkg])
		if !strings.Contains(got[pkg].Reason, why) {
			t.Fatalf("%s: reason %q, want %q", pkg, got[pkg].Reason, why)
		}
	}
	dir = copyTree(t, root)
	rewrite(t, dir, "self/self.go", "func Child() int { return 4 }", "func Child() int { return 40 }")
	allOf(t, m.Select(dir, []string{"self/self.go"}, []string{"example.com/c/self"})["example.com/c/self"])
}

func TestASelectionNeverMissesATestOnlyTheRealRunReaches(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod": "module example.com/h\n\ngo 1.24\n",
		"h.go":   "package h\n\nfunc CoverSkipped() int { return 1 }\n\nfunc ShortPath() int { return 2 }\n\nfunc LongPath() int { return 3 }\n\nfunc Child() int { return 4 }\n",
		"h_test.go": "package h\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n" +
			"func TestMain(m *testing.M) {\n\tif os.Getenv(\"H_CHILD\") == \"1\" {\n\t\tos.Exit(Child())\n\t}\n\tos.Exit(m.Run())\n}\n\n" +
			"func TestUnderCoverageSkips(t *testing.T) {\n\tif testing.CoverMode() != \"\" {\n\t\tt.Skip(\"slow under coverage\")\n\t}\n\tif CoverSkipped() != 1 {\n\t\tt.Fatal(\"cover\")\n\t}\n}\n\n" +
			"func TestShortBranch(t *testing.T) {\n\tif testing.Short() {\n\t\tif ShortPath() != 2 {\n\t\t\tt.Fatal(\"short\")\n\t\t}\n\t\treturn\n\t}\n\tif LongPath() != 3 {\n\t\tt.Fatal(\"long\")\n\t}\n}\n\n" +
			"func TestChildProcess(t *testing.T) {\n\tp, err := os.StartProcess(os.Args[0], []string{os.Args[0], \"-test.run=^$\"}, &os.ProcAttr{Env: append(os.Environ(), \"H_CHILD=1\"), Files: []*os.File{nil, os.Stdout, os.Stderr}})\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\tst, err := p.Wait()\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\tif st.ExitCode() != 4 {\n\t\tt.Fatalf(\"child %d\", st.ExitCode())\n\t}\n}\n",
	})
	m, err := impact.Learn(t.Context(), goRun{env: toolEnv}, impact.LearnOptions{
		Root: root, Dir: root, Packages: []string{"example.com/h"}, Flags: gotest.CompileFlags("-short"),
		TestFlags: gotest.BinaryFlags("-short"), Env: toolEnv, Key: "k", Files: digests(t, root), Twice: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, old, new, want string }{
		{"skipped under coverage", "func CoverSkipped() int { return 1 }", "func CoverSkipped() int { return 100 }", "TestUnderCoverageSkips"},
		{"branch taken only with -short", "func ShortPath() int { return 2 }", "func ShortPath() int { return 200 }", "TestShortBranch"},
		{"code run in a child process", "func Child() int { return 4 }", "func Child() int { return 40 }", "TestChildProcess"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := copyTree(t, root)
			rewrite(t, dir, "h.go", c.old, c.new)
			got := m.Select(dir, []string{"h.go"}, []string{"example.com/h"})["example.com/h"]
			if !got.All && !strings.Contains(" "+strings.Join(got.Tests, " ")+" ", " "+c.want+" ") {
				t.Errorf("the edit breaks %s, but the selection runs %v (%s)", c.want, got.Tests, got.Reason)
			}
		})
	}
}

func TestLearningBuildsWithTheStepsLinkFlags(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod": "module example.com/l\n\ngo 1.24\n",
		"l.go":   "package l\n\nvar mode string\n\nfunc Pick() int {\n\tif mode == \"x\" {\n\t\treturn Linked()\n\t}\n\treturn Default()\n}\n\nfunc Linked() int { return 1 }\n\nfunc Default() int { return 1 }\n",
		"l_test.go": "package l\n\nimport \"testing\"\n\n" +
			"func TestPick(t *testing.T) {\n\tif Pick() != 1 {\n\t\tt.Fatal(\"pick\")\n\t}\n}\n\n" +
			"func TestLinked(t *testing.T) {\n\tif Linked() != 1 {\n\t\tt.Fatal(\"linked\")\n\t}\n}\n",
	})
	flags := "-ldflags=-X=example.com/l.mode=x"
	m, err := impact.Learn(t.Context(), goRun{env: toolEnv}, impact.LearnOptions{
		Root: root, Dir: root, Packages: []string{"example.com/l"}, Flags: gotest.CompileFlags(flags),
		TestFlags: gotest.BinaryFlags(flags), Env: toolEnv, Key: "ldflags", Files: digests(t, root),
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := copyTree(t, root)
	rewrite(t, dir, "l.go", "func Linked() int { return 1 }", "func Linked() int { return 10 }")
	exactly(t, m.Select(dir, []string{"l.go"}, []string{"example.com/l"})["example.com/l"], "TestLinked", "TestPick")
}

func TestAMapAnEarlierLearnerWroteIsNotValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "impact.json")
	if err := os.WriteFile(path, []byte(`{"go":"go1.27.3","key":"k","files":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m, ok, err := impact.Load(path)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if m.Valid("go1.27.3", "k") {
		t.Fatal("a map learned without the step's test flags, skip and process checks was accepted")
	}
	got := m.Select(t.TempDir(), []string{"a.go"}, []string{"example.com/a"})
	allOf(t, got["example.com/a"])
}
