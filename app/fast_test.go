package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

const twoPackages = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, local: shards, shards: 2}\n"

func cachedModule(t *testing.T, yml string) (string, app.Env) {
	t.Helper()
	dir, _ := goModule(t, map[string]string{
		"a/a_test.go":  "package a\n\nimport (\n\t\"fmt\"\n\t\"testing\"\n)\n\nfunc TestA(t *testing.T) { t.Run(\"sub\", func(t *testing.T) {}) }\n\nfunc Example() {\n\tfmt.Println(\"a\")\n\t// Output: a\n}\n",
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n\nfunc TestC(t *testing.T) {}\n",
		"shinsoku.yml": yml,
	})
	commitAll(t, dir, ".shinsoku/\n")
	return dir, newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "GOCACHE="+t.TempDir())
}

func stepLogs(t *testing.T, rep runJSON) string {
	t.Helper()
	var text strings.Builder
	for _, s := range rep.Steps {
		if s.Log == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(rep.Dir, s.Log))
		if err != nil {
			t.Fatal(err)
		}
		text.Write(b)
	}
	return text.String()
}

func TestAParallelRunOfCachedReplaysComparesSameAsTheSerialRun(t *testing.T) {
	_, env := cachedModule(t, twoPackages)
	serial := cli(t, env, "run", "--serial", "--json")
	parallel := cli(t, env, "run", "--json")
	if serial.code != app.ExitOK || parallel.code != app.ExitOK {
		t.Fatalf("serial %d, parallel %d: a step without -count=1 is accepted, and its completeness check passes on replayed results\n%s%s", serial.code, parallel.code, parallel.stdout, parallel.stderr)
	}
	rep := runReport(t, parallel)
	if logs := stepLogs(t, rep); strings.Count(logs, "(cached)") != 2 {
		t.Fatalf("both shards must replay the serial run's results from go's cache:\n%s", logs)
	}
	cmp := cli(t, env, "compare", runReport(t, serial).Name, rep.Name)
	if cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "5 tests agree") || !strings.Contains(cmp.stdout, "2 packages replayed from go's test cache in "+rep.Name+" (example.com/m/a, example.com/m/b)") {
		t.Fatalf("compare: %d, want SAME with every test of the replayed packages, naming the replay\n%s%s", cmp.code, cmp.stdout, cmp.stderr)
	}
}

func TestASplitThatCannotPayRunsAsOneGoTestAndComparesSame(t *testing.T) {
	_, env := cachedModule(t, "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, target: 1m, flags: \"-count=1\"}\n")
	serial := cli(t, env, "run", "--serial", "--json")
	parallel := cli(t, env, "run", "--jobs", "4", "--json")
	if serial.code != app.ExitOK || parallel.code != app.ExitOK {
		t.Fatalf("serial %d, parallel %d\n%s%s", serial.code, parallel.code, parallel.stdout, parallel.stderr)
	}
	rep := runReport(t, parallel)
	ab, ba := []string{`go test -json -count=1 example.com/m/a example.com/m/b > "$SHINSOKU_RESULTS"`}, []string{`go test -json -count=1 example.com/m/b example.com/m/a > "$SHINSOKU_RESULTS"`}
	if len(rep.Steps) != 1 || rep.Steps[0].ID != "test#01" || !slices.Equal(rep.Steps[0].Run, ab) && !slices.Equal(rep.Steps[0].Run, ba) {
		t.Fatalf("steps %+v: two packages on four jobs run as one go test naming the listed packages", rep.Steps)
	}
	if !strings.Contains(parallel.stderr, "1 shard by gotest: runs unsplit as one go test") {
		t.Fatalf("the plan must say why it runs unsplit:\n%s", parallel.stderr)
	}
	cmp := cli(t, env, "compare", runReport(t, serial).Name, rep.Name)
	if cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "5 tests agree") {
		t.Fatalf("compare: %d\n%s%s", cmp.code, cmp.stdout, cmp.stderr)
	}
}

func TestACutPackageUnderAnOverlayIsListedAsTheOverlayGivesIt(t *testing.T) {
	slow := "package p\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSlowA(t *testing.T) { time.Sleep(300 * time.Millisecond) }\nfunc %s(t *testing.T) { time.Sleep(300 * time.Millisecond) }\n"
	dir, _ := goModule(t, map[string]string{
		"p/a_test.go":  fmt.Sprintf(slow, "TestSlowB"),
		"a_test.go.ov": fmt.Sprintf(slow, "TestOverlay"),
		"ov.json":      `{"Replace":{"p/a_test.go":"a_test.go.ov"}}`,
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -overlay=ov.json -count=1 ./...\n        split: {by: gotest, local: shards, target: 200ms, tests: true, min: 0s, flags: \"-overlay=ov.json -count=1\"}\n",
	})
	commitAll(t, dir, ".shinsoku/\n")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	serial := cli(t, env, "run", "--serial", "--json")
	parallel := cli(t, env, "run", "--jobs", "4", "--json")
	if serial.code != app.ExitOK || parallel.code != app.ExitOK {
		t.Fatalf("serial %d, parallel %d: the listing must hold TestOverlay, which the overlay gives go test, not TestSlowB on disk\n%s%s", serial.code, parallel.code, parallel.stdout, parallel.stderr)
	}
	rep := runReport(t, parallel)
	if len(rep.Steps) < 2 {
		t.Fatalf("steps %+v: the package over the target must be cut by test", rep.Steps)
	}
	cmp := cli(t, env, "compare", runReport(t, serial).Name, rep.Name)
	if cmp.code != app.ExitOK {
		t.Fatalf("compare: %d\n%s%s", cmp.code, cmp.stdout, cmp.stderr)
	}
}

func TestTheOneMachineRunRaisesPOnlyWhileTheBuildCacheIsCold(t *testing.T) {
	_, env := cachedModule(t, "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, shards: 2, min: 0s, flags: \"-count=1\"}\n")
	cold := cli(t, env, "run", "--jobs", "4", "--json")
	warm := cli(t, env, "run", "--jobs", "4", "--json")
	if cold.code != app.ExitOK || warm.code != app.ExitOK {
		t.Fatalf("cold %d, warm %d\n%s%s%s%s", cold.code, warm.code, cold.stdout, cold.stderr, warm.stdout, warm.stderr)
	}
	for name, c := range map[string]struct {
		res  result
		want bool
	}{"cold": {cold, true}, "warm": {warm, false}} {
		steps := runReport(t, c.res).Steps
		if len(steps) != 1 || len(steps[0].Run) != 1 {
			t.Fatalf("%s: steps %+v, want the step run as one go test", name, steps)
		}
		if got := strings.Contains(steps[0].Run[0], " -p="); got != c.want {
			t.Fatalf("%s build cache: -p in %q = %v, want %v", name, steps[0].Run[0], got, c.want)
		}
	}
}
