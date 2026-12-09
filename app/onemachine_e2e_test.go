package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func TestAFailingPackageInTheOneMachineRunFailsAsTheSerialRunDoes(t *testing.T) {
	needGo(t)
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, shards: 2}\n"
	dir := tmpModule(t, map[string]string{
		"shinsoku.yml": yml,
		"a/a.go":       "package a\n", "a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestPasses(t *testing.T) {}\n",
		"b/b.go": "package b\n", "b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestBreaks(t *testing.T) { t.Fatal(\"broken on purpose\") }\n",
	})
	commitAll(t, dir, ".shinsoku/\n")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "GOCACHE="+t.TempDir())
	parallel := cli(t, env, "run", "--jobs", "2", "--json")
	if parallel.code != app.ExitFail || !strings.Contains(parallel.stderr, "would share this machine") {
		t.Fatalf("parallel: exit %d, want %d from one merged go test\n%s%s", parallel.code, app.ExitFail, parallel.stdout, parallel.stderr)
	}
	par := runReport(t, parallel)
	if len(par.Steps) != 1 || par.Steps[0].ID != "test#01" || par.Steps[0].ExitCode != 1 {
		t.Fatalf("steps %+v, want the one go test of the merged plan, failed with go test's exit code 1", par.Steps)
	}
	log, err := os.ReadFile(filepath.Join(par.Dir, par.Steps[0].Log))
	if err != nil || !strings.Contains(string(log), "--- FAIL: TestBreaks") || !strings.Contains(string(log), "broken on purpose") {
		t.Fatalf("shard log %q %v, want the failing test and its message", log, err)
	}
	events, err := os.ReadFile(filepath.Join(par.Dir, par.Steps[0].Results))
	if err != nil || !strings.Contains(string(events), `"Action":"fail","Package":"example.com/tmp/b","Test":"TestBreaks"`) || !strings.Contains(string(events), `"Action":"pass","Package":"example.com/tmp/a","Test":"TestPasses"`) {
		t.Fatalf("go test -json events %v, want TestBreaks failed and TestPasses passed:\n%s", err, events)
	}
	serial := cli(t, env, "run", "--serial", "--json")
	if serial.code != app.ExitFail {
		t.Fatalf("serial: exit %d\n%s%s", serial.code, serial.stdout, serial.stderr)
	}
	cmp := cli(t, env, "compare", runReport(t, serial).Name, par.Name)
	if cmp.code != app.ExitOK || strings.Contains(cmp.stdout, "DIFF") {
		t.Fatalf("compare: exit %d, want the merged run to agree with the serial run test by test\n%s%s", cmp.code, cmp.stdout, cmp.stderr)
	}
}
