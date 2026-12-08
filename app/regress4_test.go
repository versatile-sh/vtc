package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/schema"
)

const makesAPackage = `package a

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMakesAPackageForAMoment(t *testing.T) {
	marks := filepath.Join("..", ".marks")
	if err := os.MkdirAll(marks, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(marks, "late.ran"))
	late := filepath.Join("..", "late")
	if err := os.MkdirAll(late, 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(late)
	test := "package late\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestLate(t *testing.T) {\n\t_ = os.WriteFile(\"../.marks/late.ran\", nil, 0o644)\n\tt.Fatal(\"a package the serial run never listed ran\")\n}\n"
	if err := os.WriteFile(filepath.Join(late, "late_test.go"), []byte(test), 0o644); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(marks, "late.ran")); err == nil {
			return
		}
	}
}
`

const waitsForIt = `package b

import (
	"os"
	"testing"
	"time"
)

func TestWaitsForThePackage(t *testing.T) {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat("../late"); err == nil {
			return
		}
	}
	t.Fatal("package a never made late/")
}
`

func TestAPackageMadeDuringTheRunIsNeverListedAgain(t *testing.T) {
	_, env := goModule(t, map[string]string{
		"a/a_test.go":  makesAPackage,
		"b/b_test.go":  waitsForIt,
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n",
	})
	commitAll(t, env.Dir, ".shinsoku/\n.marks/\n")
	serial := runReport(t, cli(t, env, "run", "--serial", "--json"))
	if serial.Status != schema.StatusPassed {
		t.Fatalf("serial %s: the reference run lists once, before late/ exists", serial.Status)
	}
	for i := range 20 {
		parallel := runReport(t, cli(t, env, "run", "--jobs", "2", "--json"))
		cmp := cli(t, env, "compare", serial.Name, parallel.Name)
		if parallel.Status != schema.StatusPassed || cmp.code != app.ExitOK {
			t.Fatalf("parallel run %d: %s, compare %d: a package made during the run must never be listed again\n%+v\n%s", i+1, parallel.Status, cmp.code, parallel.Steps, cmp.stdout)
		}
	}
}

func TestAFlagANeedWritesIsRefusedWhenTheStepIsReadyInBothModes(t *testing.T) {
	goenv := filepath.Join(t.TempDir(), "goenv")
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: need\n        run: go env -w GOFLAGS=-coverprofile=c.out\n        env: {GOENV: " + goenv + "}\n      - id: test\n        needs: [need]\n        run: go test -count=1 ./...\n        env: {GOENV: " + goenv + "}\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n"
	_, env := goModule(t, map[string]string{"a/a_test.go": passing, "b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n", "shinsoku.yml": yml})
	commitAll(t, env.Dir, ".shinsoku/\nc.out\n")
	var reasons []string
	var names []string
	for _, mode := range [][]string{{"--serial"}, {"--jobs", "2"}} {
		if err := os.RemoveAll(goenv); err != nil {
			t.Fatal(err)
		}
		rep := runReport(t, cli(t, env, append([]string{"run", "--json"}, mode...)...))
		names = append(names, rep.Name)
		for _, s := range rep.Steps {
			if s.ID == "test" {
				if s.Status != schema.StatusFailed || !strings.Contains(s.Reason, "-coverprofile=c.out") {
					t.Fatalf("%v: test %s %q, want it refused when ready", mode, s.Status, s.Reason)
				}
				reasons = append(reasons, s.Reason)
			}
		}
	}
	if len(reasons) != 2 || reasons[0] != reasons[1] {
		t.Fatalf("reasons %q: the refusal must read the same in both modes", reasons)
	}
	if cmp := cli(t, env, "compare", names[0], names[1]); cmp.code != app.ExitOK {
		t.Fatalf("compare %d\n%s", cmp.code, cmp.stdout)
	}
}

func TestAGoTestPrefixReachesTheListing(t *testing.T) {
	_, env := goModule(t, map[string]string{
		"a/a_test.go":         passing,
		"integ/integ_test.go": "//go:build integration\n\npackage integ\n\nimport \"testing\"\n\nfunc TestInteg(t *testing.T) { t.Fatal(\"integration\") }\n",
		"shinsoku.yml":        "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -tags=integration -count=1 ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\", command: \"go test -tags=integration {flags} {packages}\"}\n",
	})
	commitAll(t, env.Dir, ".shinsoku/\n")
	serial, parallel, cmp := serialThenParallel(t, env)
	if serial.Status != schema.StatusFailed || parallel.Status != schema.StatusFailed || cmp.code != app.ExitOK {
		t.Fatalf("serial %s, parallel %s, compare %d: the tagged package must be listed and fail in both modes\n%s", serial.Status, parallel.Status, cmp.code, cmp.stdout)
	}
}

func TestRefusedTemplatesAndFlagsStopBothModes(t *testing.T) {
	cases := map[string]struct{ run, flags, command, extra, want string }{
		"go -C":                {"go -C sub test -count=1 ./...", "-count=1", "go -C sub test {flags} {packages}", "", "between go and test"},
		"a path to go":         {"/usr/bin/go test -count=1 ./...", "-count=1", "/usr/bin/go test {flags} {packages}", "", "/usr/bin/go"},
		"env GOFLAGS launcher": {"env GOFLAGS=-tags=x go test -count=1 ./...", "-count=1", "env GOFLAGS=-tags=x go test {flags} {packages}", "", "launcher"},
		"tests with -timeout":  {"go test -count=1 -timeout 1s ./...", "-count=1 -timeout 1s", "", ", tests: true", "-timeout"},
		"-p":                   {"go test -count=1 -p=1 ./...", "-count=1 -p=1", "", "", "-p=1"},
		"-test.tags":           {"go test -count=1 -test.tags=x ./...", "-count=1 -test.tags=x", "", "", "-test.tags=x"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			split := "{by: gotest, local: shards, shards: 2, flags: \"" + c.flags + "\"" + c.extra
			if c.command != "" {
				split += ", command: \"" + c.command + "\""
			}
			_, env := goModule(t, map[string]string{"a/a_test.go": passing, "shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: " + c.run + "\n        split: " + split + "}\n"})
			commitAll(t, env.Dir, ".shinsoku/\n")
			for _, mode := range [][]string{{"run", "--serial"}, {"run"}} {
				if r := cli(t, env, mode...); r.code != app.ExitUsage || !strings.Contains(r.stderr, c.want) {
					t.Fatalf("%v: %d, want a refusal naming %s\n%s%s", mode, r.code, c.want, r.stdout, r.stderr)
				}
			}
		})
	}
}

func TestAWrapperWithRaceAndATimeoutRunsUnsplitWithANotice(t *testing.T) {
	wrapper := "#!/bin/sh\nset -e\n[ \"$1\" = --all ] && shift\npkgs=\nwhile [ \"$1\" != -- ]; do pkgs=\"$pkgs $1\"; shift; done\nshift\nexec go test \"$@\" $pkgs\n"
	_, env := goModule(t, map[string]string{
		".bin/vxtest":  wrapper,
		"a/a_test.go":  passing,
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: .bin/vxtest --all ./... -- -race -count=1 -timeout 75m\n        split: {by: gotest, local: shards, shards: 2, flags: \"-race -count=1 -timeout 75m\", command: \".bin/vxtest --all {packages} -- {flags}\"}\n",
	})
	commitAll(t, env.Dir, ".shinsoku/\n")
	serial := runReport(t, cli(t, env, "run", "--serial", "--json"))
	text := cli(t, env, "run", "--jobs", "2")
	parallel := runReport(t, cli(t, env, "run", "--jobs", "2", "--json"))
	cmp := cli(t, env, "compare", serial.Name, parallel.Name)
	if serial.Status != schema.StatusPassed || parallel.Status != schema.StatusPassed || len(parallel.Steps) != 1 || cmp.code != app.ExitOK || !strings.Contains(text.stdout, "a wrapper command runs unsplit") {
		t.Fatalf("serial %s, parallel %s %d parts, compare %d\n%s\n%s", serial.Status, parallel.Status, len(parallel.Steps), cmp.code, text.stdout, cmp.stdout)
	}
}

func TestEveryGoEnvironmentKeyThatChangesABuildReachesTheInputs(t *testing.T) {
	dir, env := goModule(t, map[string]string{"a/a_test.go": passing, "shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n"})
	commitAll(t, dir, ".shinsoku/\n")
	work := filepath.Join(t.TempDir(), "go.work")
	writeTree(t, filepath.Dir(work), map[string]string{"go.work": "go 1.21\n\nuse " + dir + "\n"})
	base := runReport(t, cli(t, newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK="+work), "run", "--json"))
	for name, extra := range map[string][]string{
		"arch level":        {archLevelEnv()},
		"CGO_CFLAGS":        {"CGO_CFLAGS=-O0"},
		"GODEBUG":           {"GODEBUG=panicnil=1"},
		"GOWORK":            {"GOWORK=off"},
		"a step env GOENV":  nil,
		"go.work's content": nil,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, dir, append([]string{"GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=" + work}, extra...)...)
			switch name {
			case "go.work's content":
				writeTree(t, filepath.Dir(work), map[string]string{"go.work": "go 1.21\n\nuse " + dir + "\n\ntoolchain go1.21.0\n"})
				defer writeTree(t, filepath.Dir(work), map[string]string{"go.work": "go 1.21\n\nuse " + dir + "\n"})
			case "a step env GOENV":
				goenv := filepath.Join(t.TempDir(), "goenv")
				writeTree(t, filepath.Dir(goenv), map[string]string{"goenv": "GOFLAGS=-tags=x\n"})
				yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n        env: {GOENV: " + goenv + "}\n"
				writeTree(t, dir, map[string]string{"shinsoku.yml": yml})
				first := runReport(t, cli(t, e, "run", "--json"))
				writeTree(t, filepath.Dir(goenv), map[string]string{"goenv": "GOFLAGS=-tags=y\n"})
				second := runReport(t, cli(t, e, "run", "--json"))
				writeTree(t, dir, map[string]string{"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n"})
				if cmp := cli(t, e, "compare", first.Name, second.Name); cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "toolchain or environment") {
					t.Fatalf("compare %d: a GOENV file a step reads changed\n%s", cmp.code, cmp.stdout)
				}
				return
			}
			other := runReport(t, cli(t, e, "run", "--json"))
			if cmp := cli(t, e, "compare", base.Name, other.Name); cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "toolchain or environment") {
				t.Fatalf("compare %d: %s changed\n%s", cmp.code, name, cmp.stdout)
			}
		})
	}
	again := runReport(t, cli(t, newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK="+work), "run", "--json"))
	if cmp := cli(t, env, "compare", base.Name, again.Name); cmp.code != app.ExitOK {
		t.Fatalf("compare %d: the same environment must give the same inputs, whatever the temporary build directory\n%s", cmp.code, cmp.stdout)
	}
}

func TestAGoTestPrefixReachesSelectedAndFilteredRuns(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":              "module example.com/tags\n\ngo 1.21\n",
		".gitignore":          ".shinsoku/\n",
		"shinsoku.yml":        "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -tags=integration -count=1 ./...\n        select: gotest\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\", command: \"go test -tags=integration {flags} {packages}\"}\n",
		"a/a_test.go":         passing,
		"integ/integ.go":      "//go:build integration\n\npackage integ\n\nfunc N() int { return 1 }\n",
		"integ/integ_test.go": "//go:build integration\n\npackage integ\n\nimport \"testing\"\n\nfunc TestInteg(t *testing.T) {\n\tif N() != 2 {\n\t\tt.Fatal(N())\n\t}\n}\n",
	})
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")
	git(t, dir, "switch", "-q", "-c", "edit")
	writeFiles(t, dir, map[string]string{"integ/integ.go": "//go:build integration\n\npackage integ\n\nfunc N() int { return 0 + 1 }\n"})
	git(t, dir, "commit", "-q", "-am", "edit the tagged package")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	for name, args := range map[string][]string{
		"--since":  {"--since", "main", "--force-selection"},
		"--filter": {"--filter", "./integ/..."},
	} {
		t.Run(name, func(t *testing.T) {
			rep := runReport(t, cli(t, env, append([]string{"run", "--jobs", "2", "--json"}, args...)...))
			var ran []string
			for _, s := range rep.Steps {
				if s.SplitOf == "test" && s.ID != "test#check" {
					ran = append(ran, s.Run[0])
				}
			}
			if rep.Status != schema.StatusFailed || !strings.Contains(strings.Join(ran, " "), "-tags=integration") || !strings.Contains(strings.Join(ran, " "), "example.com/tags/integ") {
				t.Fatalf("%s run %s, shards %q: the tagged package must be selected and run with its tags", name, rep.Status, ran)
			}
		})
	}
	if sh := cli(t, env, "shadow", "--since", "main"); !strings.Contains(sh.stdout, "AGREE  test") {
		t.Fatalf("shadow %d: the selection and the full run must both fail the tagged package\n%s%s", sh.code, sh.stdout, sh.stderr)
	}
}

func TestAPreconditionRefusalPrintsItsReasonAndFixWithoutUsage(t *testing.T) {
	dir, env := goModule(t, map[string]string{"a/a_test.go": passing, "shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: iso\n        run: \"true\"\n        isolate: worktree\n"})
	commitAll(t, dir, ".shinsoku/\n")
	writeTree(t, dir, map[string]string{"a/new.go": "package a\n"})
	r := cli(t, env, "run")
	if r.code == app.ExitOK || !strings.Contains(r.stderr, "uncommitted changes") || !strings.Contains(r.stderr, "fix:") || strings.Contains(r.stderr, "--help") || strings.Count(strings.TrimSpace(r.stderr), "\n") != 0 {
		t.Fatalf("exit %d, stderr:\n%s\nwant one line with the reason and the fix, and no usage", r.code, r.stderr)
	}
}

const writesIntoB = `package a

import (
	"os"
	"testing"
	"time"
)

func TestWritesATestIntoB(t *testing.T) {
	time.Sleep(300 * time.Millisecond)
	src := "package b\n\nimport \"testing\"\n\nfunc TestZ(t *testing.T) { t.Fatal(\"generated mid-run\") }\n"
	if err := os.WriteFile("../b/zz_gen_test.go", []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}
`

func TestATestThatWritesAnIgnoredGoFileMakesCompareSayTheTreeChanged(t *testing.T) {
	_, env := goModule(t, map[string]string{
		"a/a_test.go":  writesIntoB,
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"shinsoku.yml": oneSplitStep,
	})
	commitAll(t, env.Dir, ".shinsoku/\nzz_*\n")
	gen := filepath.Join(env.Dir, "b", "zz_gen_test.go")
	serial := runReport(t, cli(t, env, "run", "--serial", "--json"))
	if err := os.Remove(gen); err != nil {
		t.Fatal(err)
	}
	parallel := runReport(t, cli(t, env, "run", "--jobs", "2", "--json"))
	if err := os.Remove(gen); err != nil {
		t.Fatal(err)
	}
	cmp := cli(t, env, "compare", serial.Name, parallel.Name)
	for _, r := range []runJSON{serial, parallel} {
		data, err := os.ReadFile(filepath.Join(env.Dir, ".shinsoku", "runs", r.Name, "report.json"))
		if err != nil || !strings.Contains(string(data), `"end_tree"`) {
			t.Fatalf("run %s: report.json must record the tree hashed when the steps ended (err %v)", r.Name, err)
		}
		if !strings.Contains(cmp.stdout, "the tree changed during run "+r.Name) {
			t.Fatalf("compare %d:\n%s\nmust name run %s", cmp.code, cmp.stdout, r.Name)
		}
	}
	if cmp.code == app.ExitOK {
		t.Fatalf("compare %d: a run whose tree changed is never SAME", cmp.code)
	}
}

const escapesMidRun = `package a

import (
	"os"
	"testing"
	"time"
)

func TestLinksOutsideMidRun(t *testing.T) {
	time.Sleep(300 * time.Millisecond)
	if err := os.Symlink(%s, "../escape"); err != nil {
		t.Fatal(err)
	}
}
`

func TestARunWhoseEndTreeCannotBeHashedIsADiffEvenWithAllowDifferentTree(t *testing.T) {
	_, env := goModule(t, map[string]string{
		"a/a_test.go":  fmt.Sprintf(escapesMidRun, strconv.Quote(t.TempDir())),
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"shinsoku.yml": oneSplitStep,
	})
	commitAll(t, env.Dir, ".shinsoku/\n")
	link := filepath.Join(env.Dir, "escape")
	serial := runReport(t, cli(t, env, "run", "--serial", "--json"))
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	parallel := runReport(t, cli(t, env, "run", "--jobs", "2", "--json"))
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{nil, {"--allow-different-tree"}} {
		cmp := cli(t, env, append([]string{"compare", serial.Name, parallel.Name}, flags...)...)
		if cmp.code == app.ExitOK || !strings.Contains(cmp.stdout, "could not be hashed when its steps ended") {
			t.Fatalf("compare %v exit %d:\n%s\nwant DIFF naming the unhashable end tree", flags, cmp.code, cmp.stdout)
		}
	}
}
