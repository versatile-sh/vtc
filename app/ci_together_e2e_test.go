package app_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

const togetherProject = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, shards: 2, tests: true, subtests: false, flags: \"-count=1\"}\n"

func togetherTimes(t *testing.T, dir string) {
	t.Helper()
	at := time.Unix(100, 0).UTC()
	f := timing.File{Step: "test", Splitter: ci.Splitter, Machines: []timing.Machine{{Cores: 4, SideBySide: 8, TestsMS: 18100, CPUMS: 100, At: at}},
		Overhead: []timing.Sample{{Milliseconds: 100, At: at, Pass: true}}}
	units := []timing.Result{{Unit: "example.com/skew/slow", Milliseconds: 18000, Pass: true}, {Unit: "example.com/skew/mid", Milliseconds: 100, Pass: true}}
	for _, name := range []string{"TestFirst", "TestSecond"} {
		units = append(units, timing.Result{Unit: "example.com/skew/slow " + name, Milliseconds: 9000, Pass: true})
	}
	if err := f.Record(timing.Run{At: at, Units: units}); err != nil {
		t.Fatal(err)
	}
	if err := timing.Write(filepath.Join(dir, ".vtc", "times.json"), f); err != nil {
		t.Fatal(err)
	}
}

func TestCIPackageWhoseTestsNeedEachOtherPassesAsGoTestDoesAndIsNeverCutAgain(t *testing.T) {
	for _, c := range []struct {
		name, second string
		want         int
	}{
		{"a failure", "if !ready {\n\t\tt.Fatal(\"TestFirst did not run in this process\")\n\t}", 0},
		{"a panic", "if !ready {\n\t\tpanic(\"TestFirst did not run in this process\")\n\t}", 0},
		{"a real failure", "t.Fatal(\"broken\")", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := "package slow\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nvar ready bool\n\nfunc TestFirst(t *testing.T) { ready = true; time.Sleep(300 * time.Millisecond) }\n\nfunc TestSecond(t *testing.T) {\n\t" + c.second + "\n}\n"
			dir := skewRepo(t, togetherProject, map[string]string{"slow/slow_test.go": src, "mid/mid_test.go": skewTest("mid", sleepTest("TestMid", "10"))})
			env := newEnv(t, dir)
			togetherTimes(t, dir)
			mustCLI(t, env, 0, "plan", "test", "--shards", "2")
			plan := readPlan(t, dir)
			if !slices.Equal(plan.Cut, []string{"example.com/skew/slow"}) {
				t.Fatalf("cut %v, want the slow package", plan.Cut)
			}
			second := 0
			var told string
			for i, s := range plan.Shards {
				want := 0
				if slices.Contains(s.Units, "example.com/skew/slow TestSecond") {
					second, want = i, c.want
				}
				r := cli(t, env, "test", "--shard", string(rune('0'+i)))
				if r.code != want {
					t.Fatalf("shard %d: exit %d, want %d\n%s%s", i, r.code, want, r.stdout, r.stderr)
				}
				told += r.stderr
			}
			check := cli(t, env, append([]string{"check", ".vtc/plan.json", "--junit", "all.xml"}, ciShardDirs(2)...)...)
			if check.code != c.want {
				t.Fatalf("check: exit %d, want %d\n%s%s", check.code, c.want, check.stdout, check.stderr)
			}
			if !strings.Contains(told, "example.com/skew/slow") {
				t.Errorf("the shard says nothing of the whole run: %q", told)
			}
			data, err := os.ReadFile(filepath.Join(dir, ".vtc", "shards", string(rune('0'+second)), "record.json"))
			if err != nil {
				t.Fatal(err)
			}
			rec, err := ci.ParseRecord(data)
			if err != nil {
				t.Fatal(err)
			}
			if released := slices.Contains(rec.Released, "example.com/skew/slow"); released != (c.want == 0) {
				t.Errorf("released %v", rec.Released)
			}
			mustCLI(t, env, 0, append([]string{"times", "merge", ".vtc/times.json"}, ciShardDirs(2)...)...)
			mustCLI(t, env, 0, "plan", "test", "--shards", "2")
			if next := readPlan(t, dir); slices.Contains(next.Cut, "example.com/skew/slow") != (c.want == 1) {
				t.Errorf("the next plan cuts %v", next.Cut)
			}
		})
	}
}
