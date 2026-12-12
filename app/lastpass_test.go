package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

var lastPassModule = map[string]string{
	"go.mod":            "module example.com/lp\n\ngo 1.21\n",
	"shinsoku.yml":      "version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    steps:\n      - id: vet\n        run: go vet ./...\n      - id: test\n        run: go test ./...\n        select: gotest\n        split: {by: gotest, local: shards, target: 50ms}\n",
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
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=-count=1", "GOWORK=off")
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
	if same.code != app.ExitOK || !slices.Equal(same.packages, all) || same.report.Selection != nil || !strings.Contains(same.out, "nothing changed since the last pass of test") {
		t.Fatalf("nothing changed and GOFLAGS forbids a replay: every package goes to go test: %d %v\n%s", same.code, same.packages, same.out)
	}

	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nfunc A() int { return 2 - 1 }\n"})
	leaf := lastPassCLI(t, env)
	if leaf.code != app.ExitOK || !slices.Equal(leaf.packages, lp("/a", "/b")) || !slices.Equal(leaf.unaffected, lp("", "/c")) {
		t.Fatalf("an edit in a leaf runs it and its importers, the rest is unaffected: %d %v %v\n%s", leaf.code, leaf.packages, leaf.unaffected, leaf.out)
	}
	if text := cli(t, env, "report", leaf.report.Name); !strings.Contains(text.stdout, "UNAFFECTED test: 2 packages, not run and not passed: example.com/lp example.com/lp/c") {
		t.Fatalf("report:\n%s", text.stdout)
	}
	full := lastPassCLI(t, env, "--all")
	serial := cli(t, env, "run", "--serial", "--json")
	if full.code != app.ExitOK || serial.code != app.ExitOK {
		t.Fatalf("full and serial: %d %d\n%s%s", full.code, serial.code, full.out, serial.stderr)
	}
	ref := runReport(t, serial).Name
	if proof := cli(t, env, "compare"); proof.code != app.ExitOK || !strings.Contains(proof.stdout, "with "+full.report.Name) {
		t.Fatalf("compare takes the full parallel run, never the narrowed one: %d\n%s%s", proof.code, proof.stdout, proof.stderr)
	}
	if named := cli(t, env, "compare", ref, leaf.report.Name); named.code != app.ExitFail || !strings.Contains(named.stdout, "DIFF") {
		t.Fatalf("a narrowed run named in compare differs from the full one: %d\n%s%s", named.code, named.stdout, named.stderr)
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
	if back := lastPassCLI(t, env); back.code != app.ExitOK || !strings.Contains(back.out, "nothing changed since the last pass of test") {
		t.Fatalf("a failed run keeps the last pass, so the tree it passed on is measured from it: %d %q\n%s", back.code, back.test, back.out)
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

const (
	shinsokuTrusted = "version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    always: [local.conf]\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        select: gotest\n        split: {by: gotest, local: shards, target: 50ms, flags: \"-count=1\"}\n"
	testV           = "package p\n\nimport \"testing\"\n\nfunc TestV(t *testing.T) {\n\tif V() != 1 {\n\t\tt.Fatal(V())\n\t}\n}\n"
	testEmbedX      = "package p\n\nimport (\n\t\"strings\"\n\t\"testing\"\n)\n\nfunc TestEmbed(t *testing.T) {\n\tif !strings.Contains(Src, \"X = 1\") {\n\t\tt.Fatal(Src)\n\t}\n}\n"
)

var hiddenFailureModule = map[string]string{
	"go.mod":           "module example.com/hf\n\ngo 1.21\n",
	"shinsoku.yml":     shinsokuTrusted,
	".gitignore":       ".shinsoku/\ngen/\nlocal.conf\n",
	"local.conf":       "ok\n",
	"z/z.go":           "package z\n",
	"gen/gen.go":       "package gen\n\nfunc V() int { return 1 }\n",
	"a/a.go":           "package a\n\nimport \"example.com/hf/gen\"\n\nfunc A() int { return gen.V() }\n",
	"a/a_test.go":      "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal(A())\n\t}\n}\n",
	"a/testdata/x.txt": "ok\n",
	"c/c.go":           "package c\n",
	"c/c_test.go":      "package c\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestCrossTestdata(t *testing.T) {\n\tb, _ := os.ReadFile(\"../a/testdata/x.txt\")\n\tif string(b) != \"ok\\n\" {\n\t\tt.Fatalf(\"%q\", b)\n\t}\n}\n",
	"e/e.go":           "package e\n",
	"e/e_test.go":      "package e\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestLocalConf(t *testing.T) {\n\tb, _ := os.ReadFile(\"../local.conf\")\n\tif string(b) != \"ok\\n\" {\n\t\tt.Fatalf(\"%q\", b)\n\t}\n}\n",
	"m/m.go":           "package p\n\nimport _ \"embed\"\n\n//go:embed sub/x.go\nvar Src string\n",
	"m/sub/x.go":       "package sub\n\nconst X = 1\n",
	"m/m_test.go":      testEmbedX,
	"t/t.go":           "package p\n\nimport _ \"embed\"\n\n//go:embed sub/x_test.go\nvar Src string\n",
	"t/sub/s.go":       "package sub\n",
	"t/sub/x_test.go":  "package sub\n\nconst X = 1\n",
	"t/t_test.go":      testEmbedX,
}

var symlinkedModule = map[string]string{
	"go.mod":       "module example.com/sl\n\ngo 1.21\n",
	"shinsoku.yml": shinsokuTrusted,
	".gitignore":   ".shinsoku/\n",
	"z/z.go":       "package z\n",
	"u/shared.go":  "package p\n\nfunc V() int { return 1 }\n",
	"l/l_test.go":  testV,
	"b/b.go":       "package b\n",
	"s/one.go":     "package p\n\nfunc V() int { return 1 }\n",
	"s/_two.go":    "package p\n\nfunc V() int { return 2 }\n",
	"i/i_test.go":  testV,
}

var symlinkedLinks = map[string]string{
	"l/shared.go": "../u/shared.go",
	"b/_link.go":  "../s/one.go",
	"i/shared.go": "../b/_link.go",
}

type breakCase struct {
	name   string
	file   string
	broken string
	link   string
	target string
}

func TestABareRunNeverPassesWhereRunAllFails(t *testing.T) {
	t.Run("without symlinks", func(t *testing.T) {
		assertBareNeverPasses(t, hiddenFailureModule, nil, []breakCase{
			{name: "a Go file in an ignored folder, imported by a", file: "gen/gen.go", broken: "package gen\n\nfunc V() int { return 2 }\n"},
			{name: "the testdata of a, read by the test of c", file: "a/testdata/x.txt", broken: "broken\n"},
			{name: "an ignored file named in always, read by the test of e", file: "local.conf", broken: "broken\n"},
			{name: "a Go file of package m/sub, embedded by m", file: "m/sub/x.go", broken: "package sub\n\nconst X = 2\n"},
			{name: "a test file of package t/sub, embedded by t", file: "t/sub/x_test.go", broken: "package sub\n\nconst X = 2\n"},
		})
	})
	t.Run("with symlinks", func(t *testing.T) {
		assertBareNeverPasses(t, symlinkedModule, symlinkedLinks, []breakCase{
			{name: "the target of a symlinked Go file of l", file: "u/shared.go", broken: "package p\n\nfunc V() int { return 2 }\n"},
			{name: "the middle link of a chain retargeted", link: "b/_link.go", target: "../s/_two.go"},
			{name: "the end of a chain edited", file: "s/one.go", broken: "package p\n\nfunc V() int { return 2 }\n"},
		})
	})
}

func TestEveryWayAPackageReadsAGoFileFailsABareRunWhereRunAllFails(t *testing.T) {
	kinds := []struct {
		name, file, body, broken string
		with                     map[string]string
	}{
		{"compiled", "v.go", "package p\n\nfunc V() int { return 1 }\n", "package p\n\nfunc V() int { return 2 }\n", map[string]string{"p_test.go": testV}},
		{"test", "h_test.go", "package p\n\nfunc V() int { return 1 }\n", "package p\n\nfunc V() int { return 2 }\n", map[string]string{"p.go": "package p\n", "p_test.go": testV}},
		{"xtest", "h_test.go", "package p_test\n\nfunc V() int { return 1 }\n", "package p_test\n\nfunc V() int { return 2 }\n", map[string]string{"p.go": "package p\n", "x_test.go": strings.Replace(testV, "package p\n", "package p_test\n", 1)}},
		{"embedded", "sub/x.go", "package sub\n\nconst X = 1\n", "package sub\n\nconst X = 2\n", map[string]string{"p.go": "package p\n\nimport _ \"embed\"\n\n//go:embed sub/x.go\nvar Src string\n", "p_test.go": testEmbedX}},
	}
	direct := map[string]string{"go.mod": "module example.com/direct\n\ngo 1.21\n", "shinsoku.yml": shinsokuTrusted, ".gitignore": ".shinsoku/\n", "z/z.go": "package z\n"}
	linked := map[string]string{"go.mod": "module example.com/linked\n\ngo 1.21\n", "shinsoku.yml": shinsokuTrusted, ".gitignore": ".shinsoku/\n", "z/z.go": "package z\n"}
	links := map[string]string{}
	var directCases, linkedCases []breakCase
	for _, k := range kinds {
		d := k.name + "_direct"
		for f, body := range k.with {
			direct[d+"/"+f] = body
		}
		direct[d+"/"+k.file] = k.body
		directCases = append(directCases, breakCase{name: k.name + ", direct", file: d + "/" + k.file, broken: k.broken})
		if k.name == "embedded" {
			continue
		}
		for _, shape := range []string{"one", "chain"} {
			d := k.name + "_" + shape
			for f, body := range k.with {
				linked[d+"/"+f] = body
			}
			end := "tgt/" + d + "/" + k.file
			linked[end] = k.body
			linked["tgt/"+d+"/doc.go"] = "package p\n"
			links[d+"/"+k.file] = "../" + end
			if shape == "chain" {
				mid := "mid/" + d + "/_" + k.file
				linked["mid/"+d+"/doc.go"] = "package p\n"
				links[mid] = "../../" + end
				links[d+"/"+k.file] = "../" + mid
				alt := "tgt/" + d + "/_alt_" + k.file
				linked[alt] = k.broken
				linkedCases = append(linkedCases, breakCase{name: k.name + ", chain, middle link retargeted", link: mid, target: "../../" + alt})
			}
			linkedCases = append(linkedCases, breakCase{name: k.name + ", " + shape + ", end edited", file: end, broken: k.broken})
		}
	}
	t.Run("direct", func(t *testing.T) { assertBareNeverPasses(t, direct, nil, directCases) })
	t.Run("through symlinks", func(t *testing.T) { assertBareNeverPasses(t, linked, links, linkedCases) })
	t.Run("embedded through a symlink", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"go.mod": "module example.com/e\n\ngo 1.21\n", "tgt/x.go": "package tgt\n", "p/p.go": kinds[3].with["p.go"]})
		if err := os.MkdirAll(filepath.Join(dir, "p", "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../tgt/x.go", filepath.Join(dir, "p", "sub", "x.go")); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "build", "./...")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "cannot embed irregular file") {
			t.Fatalf("go must refuse to embed a symlink, so no run can pass: %v\n%s", err, out)
		}
	})
}

func assertBareNeverPasses(t *testing.T, files, links map[string]string, cases []breakCase) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, files)
	for link, target := range links {
		relink(t, dir, link, target)
	}
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "init")
	git(t, dir, "switch", "-q", "-c", "leaf")
	writeFiles(t, dir, map[string]string{"z/z.go": "package z\n\nfunc Z() int { return 1 }\n"})
	commitChange(t, dir, "change z")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	if sh := cli(t, env, "shadow", "--since", "main"); sh.code != app.ExitOK {
		t.Fatalf("shadow: %d\n%s%s", sh.code, sh.stdout, sh.stderr)
	}
	if first := cli(t, env, "run"); first.code != app.ExitOK {
		t.Fatalf("first run: %d\n%s", first.code, first.stderr)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.link != "" {
				relink(t, dir, c.link, c.target)
			} else {
				writeFiles(t, dir, map[string]string{c.file: c.broken})
			}
			for i := range 2 {
				if bare := cli(t, env, "run"); bare.code != app.ExitFail {
					t.Fatalf("bare run %d passed where run --all fails: %d\n%s%s", i+1, bare.code, bare.stdout, bare.stderr)
				}
			}
			if all := cli(t, env, "run", "--all"); all.code != app.ExitFail {
				t.Fatalf("run --all: %d", all.code)
			}
			if c.link != "" {
				relink(t, dir, c.link, links[c.link])
			} else {
				writeFiles(t, dir, map[string]string{c.file: files[c.file]})
			}
			if fixed := cli(t, env, "run", "--all"); fixed.code != app.ExitOK {
				t.Fatalf("restored: %d\n%s", fixed.code, fixed.stderr)
			}
		})
	}
}

func relink(t *testing.T, dir, link, target string) {
	t.Helper()
	at := filepath.Join(dir, filepath.FromSlash(link))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(at); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

func commitChange(t *testing.T, dir, msg string) {
	t.Helper()
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", msg)
}

func TestACiPushToTheDefaultBranchOrAScheduleRunsEveryPackageAndSaysWhy(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, lastPassModule)
	git(t, dir, "init", "-q", "-b", "main")
	commitChange(t, dir, "init")
	base := []string{"GOTOOLCHAIN=local", "GOFLAGS=-count=1", "GOWORK=off"}
	plain := newEnv(t, dir, base...)
	if sh := cli(t, plain, "shadow", "--since", "main"); sh.code != app.ExitOK {
		t.Fatalf("shadow: %d\n%s%s", sh.code, sh.stdout, sh.stderr)
	}
	if first := lastPassCLI(t, plain); first.code != app.ExitOK {
		t.Fatalf("first run: %d\n%s", first.code, first.out)
	}
	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nfunc A() int { return 2 - 1 }\n"})
	if narrowed := lastPassCLI(t, plain); !slices.Equal(narrowed.packages, lp("/a", "/b")) || strings.Contains(narrowed.out, "scope    all") {
		t.Fatalf("without a CI event an edit in a leaf runs it and its importers: %v\n%s", narrowed.packages, narrowed.out)
	}
	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nfunc A() int { return 3 - 2 }\n"})
	for _, c := range []struct {
		name, why string
		env       []string
	}{
		{"a schedule", "a scheduled run", []string{"GITHUB_EVENT_NAME=schedule"}},
		{"a push to the default branch", "a push to the default branch", []string{"GITHUB_EVENT_NAME=push", "GITHUB_REF=refs/heads/main"}},
	} {
		env := newEnv(t, dir, append(slices.Clone(base), c.env...)...)
		r := lastPassCLI(t, env)
		if r.code != app.ExitOK || !slices.Equal(r.packages, lp("", "/a", "/b", "/c")) || !strings.Contains(r.out, "scope    all: "+c.why) {
			t.Fatalf("%s runs every package: %d %v\n%s", c.name, r.code, r.packages, r.out)
		}
	}
	for flag, why := range map[string]string{"--force": "--force", "--serial": "--serial, the reference run"} {
		r := lastPassCLI(t, plain, flag)
		if r.code != app.ExitOK || !strings.Contains(r.out, "scope    all: "+why) {
			t.Fatalf("%s: %d\n%s", flag, r.code, r.out)
		}
	}
	forced := lastPassCLI(t, plain, "--all")
	if forced.code != app.ExitOK || !slices.Equal(forced.packages, lp("", "/a", "/b", "/c")) || !strings.Contains(forced.out, "scope    all: --all") {
		t.Fatalf("--all: %d %v\n%s", forced.code, forced.packages, forced.out)
	}
}
