package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/ci"
)

const modulesVxtest = "#!/bin/sh\nset -e\nprintf '%s %s\\n' \"$(pwd)\" \"$*\" >> \"$VXTEST_LOG\"\n[ \"$1\" = --all ] || exit 64\nshift\npkgs=\nwhile [ \"$1\" != -- ]; do pkgs=\"$pkgs $1\"; shift; done\nshift\nexec go test \"$@\" $pkgs\n"

const modulesProject = `version: 1
gates:
  check:
    steps:
      - id: test
        run: .bin/vxtest --all ./... -- -count=1
        split:
          by: gotest
          shards: 3
          tests: true
          flags: "-count=1"
          command: ".bin/vxtest --all {packages} -- {flags}"
          modules: [".", other]
          package-flags: ["example.com/other/spawn=-short"]
          package-env: ["example.com/other/spawn=VXTEST_SPAWNTRACE=off"]
`

const spawnTest = `package spawn

import (
	"os"
	"testing"
)

func TestOnlyUntraced(t *testing.T) {
	if os.Getenv("VXTEST_SPAWNTRACE") != "off" || !testing.Short() {
		t.Fatalf("tracer %q short %v: the package rules did not reach this package", os.Getenv("VXTEST_SPAWNTRACE"), testing.Short())
	}
}
`

const plainTest = `package x

import (
	"os"
	"testing"
)

func TestNeverUntraced(t *testing.T) {
	if os.Getenv("VXTEST_SPAWNTRACE") != "" || testing.Short() {
		t.Fatalf("tracer %q short %v: the rules of another package leaked here", os.Getenv("VXTEST_SPAWNTRACE"), testing.Short())
	}
}

func TestSecond(t *testing.T) {}
`

func modulesRepo(t *testing.T, project string) (string, app.Env, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "vxtest.log")
	dir, _ := goModule(t, map[string]string{
		".bin/vxtest":           modulesVxtest,
		"a/a_test.go":           passing,
		"b/b_test.go":           "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"other/go.mod":          "module example.com/other\n\ngo 1.21\n",
		"other/x/x_test.go":     plainTest,
		"other/spawn/s_test.go": spawnTest,
		"shinsoku.yml":          project,
	})
	commitAll(t, dir, ".shinsoku/\n")
	return dir, newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "VXTEST_LOG="+log), log
}

func streamOf(t *testing.T, dir string, extraEnv []string, flags ...string) ci.Stream {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"test", "-json", "-count=1"}, flags...)...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "VXTEST_SPAWNTRACE="), extraEnv...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go test in %s: %v\n%s", dir, err, out)
	}
	s, err := ci.ReadStream(out)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func resultLines(s ci.Stream) []string {
	var out []string
	for _, p := range s.Packages {
		out = append(out, "package "+p.Name+" "+p.Result)
	}
	for pkg, tests := range s.Tests {
		for _, r := range tests {
			out = append(out, "test "+pkg+"."+r.Name+" "+r.Result)
		}
	}
	slices.Sort(out)
	return out
}

func TestCIModulesShardsCoverTheSerialRunOfEveryModuleOnce(t *testing.T) {
	dir, env, log := modulesRepo(t, modulesProject)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "3")
	p := readPlan(t, dir)
	if len(p.Modules) != 2 || p.Modules[0].Dir != "." || p.Modules[1].Dir != "other" || p.Identity.Routing == "" {
		t.Fatalf("modules %+v routing %q: the plan must record where each package runs and the rules that apply", p.Modules, p.Identity.Routing)
	}
	if got := p.ModuleDirs()["example.com/other/x"]; got != "other" {
		t.Fatalf("example.com/other/x runs in %q, want other", got)
	}
	shards := ciShardDirs(3)
	for i := range shards {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
	}
	ok := mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, shards...)...)
	if !strings.Contains(ok.stdout, "PASS: every planned unit ran exactly once") {
		t.Fatalf("check output:\n%s", ok.stdout)
	}

	var union ci.Stream
	union.Tests = map[string][]ci.Result{}
	for _, shard := range shards {
		data, err := os.ReadFile(filepath.Join(dir, shard, ci.StreamFile))
		if err != nil {
			t.Fatal(err)
		}
		s, err := ci.ReadStream(data)
		if err != nil {
			t.Fatal(err)
		}
		union.Packages = append(union.Packages, s.Packages...)
		for pkg, tests := range s.Tests {
			union.Tests[pkg] = append(union.Tests[pkg], tests...)
		}
	}
	serial := ci.Stream{Tests: map[string][]ci.Result{}}
	for _, run := range []struct {
		dir   string
		env   []string
		flags []string
	}{
		{dir, nil, []string{"./..."}},
		{filepath.Join(dir, "other"), nil, []string{"./x"}},
		{filepath.Join(dir, "other"), []string{"VXTEST_SPAWNTRACE=off"}, []string{"-short", "./spawn"}},
	} {
		s := streamOf(t, run.dir, run.env, run.flags...)
		serial.Packages = append(serial.Packages, s.Packages...)
		for pkg, tests := range s.Tests {
			serial.Tests[pkg] = append(serial.Tests[pkg], tests...)
		}
	}
	got, want := resultLines(union), resultLines(serial)
	if !slices.Equal(got, want) || len(want) < 8 {
		t.Fatalf("the union of the shards differs from the serial run of every module:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the wrapper never ran: %v", err)
	}
	seen := map[string]string{}
	root := filepath.Base(dir)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		where, rest, _ := strings.Cut(line, " --all ")
		pkgs, flags, found := strings.Cut(rest, " -- ")
		if !found {
			t.Fatalf("wrapper line %q is not <dir> --all <packages> -- <flags>", line)
		}
		for _, pkg := range strings.Fields(pkgs) {
			if _, dup := seen[pkg]; dup {
				t.Fatalf("%s was handed to the wrapper twice", pkg)
			}
			seen[pkg] = where
			inOther := strings.HasSuffix(filepath.ToSlash(where), "/"+root+"/other")
			inRoot := strings.HasSuffix(filepath.ToSlash(where), "/"+root)
			if want := strings.HasPrefix(pkg, "example.com/other/"); want != inOther || (!inOther && !inRoot) {
				t.Fatalf("%s ran in %s, want the %s module of %s", pkg, where, map[bool]string{true: "other", false: "root"}[want], root)
			}
			if short := strings.Contains(flags, " -short"); short != (pkg == "example.com/other/spawn") {
				t.Fatalf("%s ran with flags %q: -short must reach only example.com/other/spawn", pkg, flags)
			}
			if len(strings.Fields(pkgs)) != 1 && pkg == "example.com/other/spawn" {
				t.Fatalf("example.com/other/spawn shares a command with %q, so its own words would reach them", pkgs)
			}
		}
	}
	for _, pkg := range []string{"example.com/m/a", "example.com/m/b", "example.com/other/x", "example.com/other/spawn"} {
		if _, ok := seen[pkg]; !ok {
			t.Fatalf("%s never reached the wrapper: %v", pkg, seen)
		}
	}
}

func TestCIModulesRefuseAShardPlannedWithOtherRouting(t *testing.T) {
	dir, env, _ := modulesRepo(t, modulesProject)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	writeTree(t, dir, map[string]string{"shinsoku.yml": strings.Replace(modulesProject, "VXTEST_SPAWNTRACE=off", "VXTEST_SPAWNTRACE=on", 1)})
	git(t, dir, "commit", "-q", "-am", "other env")
	r := cli(t, env, "test", "--shard", "0")
	if r.code == app.ExitOK || !strings.Contains(r.stderr+r.stdout, "routing") {
		t.Fatalf("exit %d, want a refusal naming the routing:\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestCIModulesRefuseWhatTheyCannotMapAcrossModules(t *testing.T) {
	_, env, _ := modulesRepo(t, modulesProject)
	for _, flag := range []string{"--affected", "--build"} {
		r := cli(t, env, "plan", "test", "--shards", "2", flag)
		if r.code != app.ExitUsage || !strings.Contains(r.stderr, "has modules") {
			t.Fatalf("%s: exit %d, stderr:\n%s", flag, r.code, r.stderr)
		}
	}
}

func TestCIModulesRefuseBadOptions(t *testing.T) {
	for want, change := range map[string][2]string{
		"not a directory under the step's directory": {"modules: [\".\", other]", "modules: [\"../up\"]"},
		"which is not <import path>=<value>":         {"example.com/other/spawn=-short", "-short"},
		"GOFLAGS in package-env":                     {"VXTEST_SPAWNTRACE=off", "GOFLAGS=-v"},
		"not a flag shinsoku knows":                  {"example.com/other/spawn=-short", "example.com/other/spawn=other/x"},
	} {
		t.Run(want, func(t *testing.T) {
			_, env, _ := modulesRepo(t, strings.Replace(modulesProject, change[0], change[1], 1))
			r := cli(t, env, "plan", "test", "--shards", "2")
			if r.code == app.ExitOK || !strings.Contains(r.stderr, want) {
				t.Fatalf("exit %d, want %q in:\n%s", r.code, want, r.stderr)
			}
		})
	}
}
