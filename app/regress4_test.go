package app_test

import (
	"os"
	"path/filepath"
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
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, shards: 2, flags: \"-count=1\"}\n",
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
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: need\n        run: go env -w GOFLAGS=-coverprofile=c.out\n        env: {GOENV: " + goenv + "}\n      - id: test\n        needs: [need]\n        run: go test -count=1 ./...\n        env: {GOENV: " + goenv + "}\n        split: {by: gotest, shards: 2, flags: \"-count=1\"}\n"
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
		"shinsoku.yml":        "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -tags=integration -count=1 ./...\n        split: {by: gotest, shards: 2, flags: \"-count=1\", command: \"go test -tags=integration {flags} {packages}\"}\n",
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
			split := "{by: gotest, shards: 2, flags: \"" + c.flags + "\"" + c.extra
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
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: .bin/vxtest --all ./... -- -race -count=1 -timeout 75m\n        split: {by: gotest, shards: 2, flags: \"-race -count=1 -timeout 75m\", command: \".bin/vxtest --all {packages} -- {flags}\"}\n",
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
