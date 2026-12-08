package jest_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/split/jest"
	"github.com/versatile-sh/shinsoku/timing"
)

func needNode(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("short mode: skipping the Jest install")
	}
	for _, name := range []string{"node", "npx", "npm"} {
		if _, err := exec.LookPath(name); err != nil || os.Getenv("SHINSOKU_SKIP_JEST_E2E") != "" {
			t.Skipf("%s is not installed or SHINSOKU_SKIP_JEST_E2E is set", name)
		}
	}
}

func copyProject(t *testing.T) string {
	t.Helper()
	dest := t.TempDir()
	root := filepath.Join("testdata", "project")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "npm", "ci", "--no-fund", "--no-audit", "--ignore-scripts")
	cmd.Dir = dest
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("npm ci: %v\n%s", err, out)
	}
	return dest
}

func runIn(t *testing.T, dir string, argv []string, env ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), append([]string{"JEST_JUNIT_SUITE_NAME={filepath}", "CI=true"}, env...)...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		t.Fatalf("%v: %v\n%s", argv, err, out)
	}
}

type outcome map[string]string

func outcomes(res ...jest.Results) outcome {
	out := outcome{}
	for _, r := range res {
		for _, f := range r.Files {
			out[f.Path] = f.Status
			if f.Status == "focused" {
				out[f.Path] = jest.StatusPassed
			}
			for _, tc := range f.Tests {
				if tc.Status == jest.StatusPassed || tc.Status == jest.StatusFailed {
					out[jest.TestID(f.Path, tc.Name)] = tc.Status
				}
			}
		}
	}
	return out
}

func readResults(t *testing.T, dir, path string) jest.Results {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	res, err := jest.ParseResults(dir, raw)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

type split struct {
	results  []jest.Results
	coverage [][]byte
	junit    [][]byte
}

func runPlan(t *testing.T, dir string, plan jest.Plan, tag string) split {
	t.Helper()
	var out split
	for _, shard := range plan.Shards {
		for i, inv := range shard.Invocations() {
			base := filepath.Join(dir, "out", fmt.Sprintf("%s-%d-%d", tag, shard.Index, i))
			argv, err := inv.Command(base+".json", []string{
				"--coverage", "--coverageDirectory=" + base + "-cov",
				"--reporters=default", "--reporters=jest-junit",
			})
			if err != nil {
				t.Fatal(err)
			}
			junit := base + "-junit.xml"
			runIn(t, dir, argv, "JEST_JUNIT_OUTPUT_DIR="+filepath.Dir(junit), "JEST_JUNIT_OUTPUT_NAME="+filepath.Base(junit))
			out.results = append(out.results, readResults(t, dir, base+".json"))
			for dst, src := range map[*[][]byte]string{&out.coverage: base + "-cov/coverage-final.json", &out.junit: junit} {
				raw, err := os.ReadFile(src)
				if err != nil {
					t.Fatal(err)
				}
				*dst = append(*dst, raw)
			}
		}
	}
	return out
}

func TestSplitRunsMatchTheUnsplitRun(t *testing.T) {
	needNode(t)
	dir := copyProject(t)
	if err := os.MkdirAll(filepath.Join(dir, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	tests, err := jest.New(jest.Exec())
	if err != nil {
		t.Fatal(err)
	}
	whole := filepath.Join(dir, "out", "whole.json")
	runIn(t, dir, []string{"npx", "jest", "--json", "--outputFile=" + whole, "--coverage", "--coverageDirectory=" + filepath.Join(dir, "out", "whole-cov"), "--reporters=default", "--reporters=jest-junit"}, "JEST_JUNIT_OUTPUT_DIR="+filepath.Join(dir, "out"))
	unsplit := readResults(t, dir, whole)
	wantCov, err := os.ReadFile(filepath.Join(dir, "out", "whole-cov", "coverage-final.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantCov, err = jest.NormalizeCoverage(wantCov)
	if err != nil {
		t.Fatal(err)
	}
	want := outcomes(unsplit)
	if want["tests/broken.test.js"] != jest.StatusFailed || len(want) < 20 {
		t.Fatalf("unsplit outcomes %v", want)
	}

	wholeXML, err := os.ReadFile(filepath.Join(dir, "out", "junit.xml"))
	if err != nil {
		t.Fatal(err)
	}
	mergedWhole, err := jest.MergeJUnit(wholeXML)
	if err != nil {
		t.Fatal(err)
	}
	parsedWhole, err := jest.ParseJUnit(dir, mergedWhole)
	if err != nil {
		t.Fatal(err)
	}
	wantN, wantSkipped := junitCounts(parsedWhole)
	t.Logf("unsplit junit: %d tests, %d skipped", wantN, wantSkipped)

	timings := filepath.Join(dir, "out", "timings.json")
	store := timing.Store{Path: timings}
	for i := range 3 {
		if err := store.Record(jest.Timings(time.Unix(int64(100+i), 0), true, unsplit)); err != nil {
			t.Fatal(err)
		}
	}
	times, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}

	skewed := times
	for i := range 5 {
		units := []timing.Result{{Unit: "tests/slow.test.js", Milliseconds: 60000, Pass: true}}
		for j := range 6 {
			units = append(units, timing.Result{Unit: jest.TestID("tests/slow.test.js", fmt.Sprintf("slow spins %d (a+b)", j)), Milliseconds: 9000, Pass: true})
		}
		if err := skewed.Record(timing.Run{At: time.Unix(int64(200+i), 0), Units: units}); err != nil {
			t.Fatal(err)
		}
	}
	var last struct {
		plan jest.Plan
		got  split
	}
	for _, level := range []string{jest.LevelFile, jest.LevelTest} {
		for _, k := range []int{2, 4} {
			plan, err := tests.Plan(t.Context(), jest.Options{Dir: dir, Times: skewed, Count: k, Level: level})
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Shards) != k {
				t.Fatalf("%s k=%d: %d shards", level, k, len(plan.Shards))
			}
			if level == jest.LevelFile && len(plan.Cut) != 0 {
				t.Fatalf("file level cut %v", plan.Cut)
			}
			if level == jest.LevelTest && len(plan.Cut["tests/slow.test.js"]) != 6 {
				t.Fatalf("k=%d should cut the slow file: cut %v", k, plan.Cut)
			}
			got := runPlan(t, dir, plan, fmt.Sprintf("%s%d", level, k))
			last.plan, last.got = plan, got
			now, err := tests.List(t.Context(), dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			var paths []string
			for _, f := range now {
				paths = append(paths, f.Path)
			}
			if err := plan.Check(got.results, paths); err != nil {
				t.Fatalf("%s k=%d: %v", level, k, err)
			}
			have := outcomes(got.results...)
			for id, status := range want {
				if have[id] != status {
					t.Errorf("%s k=%d: %s is %q, unsplit %q", level, k, id, have[id], status)
				}
			}
			if len(have) != len(want) {
				t.Errorf("%s k=%d: %d outcomes, unsplit %d", level, k, len(have), len(want))
			}
			merged, err := jest.MergeCoverage(got.coverage...)
			if err != nil {
				t.Fatal(err)
			}
			if level == jest.LevelFile && string(merged) != string(wantCov) {
				t.Errorf("k=%d: merged coverage differs from the unsplit run's:\n%s\n%s", k, merged, wantCov)
			}
			if level == jest.LevelTest && !slices.Equal(coverageFiles(t, merged), coverageFiles(t, wantCov)) {
				t.Errorf("k=%d: test-level coverage covers other files than the unsplit run", k)
			}
			xml, err := jest.MergeJUnit(got.junit...)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := jest.ParseJUnit(dir, xml)
			if err != nil {
				t.Fatal(err)
			}
			if n, sk := junitCounts(parsed); n != wantN || sk != wantSkipped {
				t.Errorf("%s k=%d: junit has %d tests and %d skipped, unsplit %d and %d", level, k, n, sk, wantN, wantSkipped)
			}
			if failed := outcomesFailed(parsed); !slices.Equal(failed, outcomesFailed(unsplit)) {
				t.Errorf("%s k=%d: junit failures %v, unsplit %v", level, k, failed, outcomesFailed(unsplit))
			}
			if md := jest.Summary(got.results...); !strings.Contains(md, "Jest failed:") || !strings.Contains(md, "tests/broken.test.js") {
				t.Errorf("summary:\n%s", md)
			}
		}
	}

	late := filepath.Join(dir, "tests", "late.test.js")
	if err := os.WriteFile(late, []byte("test('late', () => {})\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now, err := tests.List(t.Context(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range now {
		paths = append(paths, f.Path)
	}
	if err := last.plan.Check(last.got.results, paths); err == nil || !strings.Contains(err.Error(), "unexpected tests/late.test.js") {
		t.Fatalf("a file added after planning: %v", err)
	}
}

func coverageFiles(t *testing.T, raw []byte) []string {
	t.Helper()
	var cov map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cov); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(cov))
}

func outcomesFailed(r jest.Results) []string {
	var out []string
	for id, status := range outcomes(r) {
		if status == jest.StatusFailed && strings.Contains(id, jest.Sep) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func junitCounts(r jest.Results) (tests, skipped int) {
	for _, f := range r.Files {
		tests += len(f.Tests)
		for _, tc := range f.Tests {
			if tc.Status == jest.StatusPending {
				skipped++
			}
		}
	}
	return tests, skipped
}

func TestCutFileThatLostAndRenamedTestsStillChecksOnTheFirstRun(t *testing.T) {
	needNode(t)
	dir := copyProject(t)
	if err := os.MkdirAll(filepath.Join(dir, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	tests, err := jest.New(jest.Exec())
	if err != nil {
		t.Fatal(err)
	}
	before := filepath.Join(dir, "out", "before.json")
	runIn(t, dir, []string{"npx", "jest", "--json", "--outputFile=" + before}, "JEST_JUNIT_OUTPUT_DIR="+filepath.Join(dir, "out"))
	var times timing.File
	for i := range 5 {
		run := jest.Timings(time.Unix(int64(100+i), 0), true, readResults(t, dir, before))
		run.Units = append(run.Units, timing.Result{Unit: "tests/slow.test.js", Milliseconds: 60000, Pass: true})
		for j := range 6 {
			run.Units = append(run.Units, timing.Result{Unit: jest.TestID("tests/slow.test.js", fmt.Sprintf("slow spins %d (a+b)", j)), Milliseconds: 9000, Pass: true})
		}
		if err := times.Record(run); err != nil {
			t.Fatal(err)
		}
	}
	edited := "const { add } = require('../src/math')\n\ndescribe('slow', () => {\n  for (let i = 1; i < 6; i++) {\n    const title = i === 1 ? 'renamed' : `spins ${i} (a+b)`\n    test(title, () => {\n      expect(add(i, i)).toBe(2 * i)\n    })\n  }\n  test('brand new', () => {\n    expect(add(1, 1)).toBe(2)\n  })\n})\n"
	if err := os.WriteFile(filepath.Join(dir, "tests", "slow.test.js"), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	whole := filepath.Join(dir, "out", "whole.json")
	runIn(t, dir, []string{"npx", "jest", "--json", "--outputFile=" + whole, "--reporters=default", "--reporters=jest-junit"}, "JEST_JUNIT_OUTPUT_DIR="+filepath.Join(dir, "out"))
	want := outcomes(readResults(t, dir, whole))
	wholeXML, err := os.ReadFile(filepath.Join(dir, "out", "junit.xml"))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := jest.MergeJUnit(wholeXML)
	if err != nil {
		t.Fatal(err)
	}
	parsedWhole, err := jest.ParseJUnit(dir, merged)
	if err != nil {
		t.Fatal(err)
	}
	wantN, wantSkipped := junitCounts(parsedWhole)
	for _, k := range []int{2, 4} {
		plan, err := tests.Plan(t.Context(), jest.Options{Dir: dir, Times: times, Count: k, Level: jest.LevelTest})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Cut["tests/slow.test.js"]) != 6 {
			t.Fatalf("k=%d: the slow file should be cut by its old tests: %v", k, plan.Cut)
		}
		got := runPlan(t, dir, plan, fmt.Sprintf("edit%d", k))
		if err := plan.Check(got.results, nil); err != nil {
			t.Fatalf("k=%d: %v", k, err)
		}
		have := outcomes(got.results...)
		for id, status := range want {
			if have[id] != status {
				t.Errorf("k=%d: %s is %q, unsplit %q", k, id, have[id], status)
			}
		}
		xml, err := jest.MergeJUnit(got.junit...)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := jest.ParseJUnit(dir, xml)
		if err != nil {
			t.Fatal(err)
		}
		if n, sk := junitCounts(parsed); n != wantN || sk != wantSkipped {
			t.Errorf("k=%d: junit %d tests %d skipped, unsplit %d and %d", k, n, sk, wantN, wantSkipped)
		}
	}
}
