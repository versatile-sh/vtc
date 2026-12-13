package jest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/jest"
	"github.com/versatile-sh/vtc/internal/timing"
)

const weird = `
test('a.b', () => {})
test('aXb', () => {})
test('a*b', () => {})
test('a(b)', () => {})
test('[x]', () => {})
test('a|b', () => {})
test('$x', () => {})
test('^y', () => {})
test('back\\slash', () => {})
test('add', () => {})
test('add one', () => {})
test('add one more', () => {})
test('  spaced  ', () => {})
describe('outer', () => { test('inner x', () => {}) })
describe('outer inner', () => { test('x', () => {}) })
describe('d1', () => { test('same', () => {}) })
describe('d2', () => { test('same', () => {}) })
describe('', () => { test('empty describe', () => {}) })
test.each([1, 2, 3])('each %i', (n) => { expect(n).toBeGreaterThan(0) })
test.each` + "`a | b\n ${1} | ${2}\n ${3} | ${4}`" + `('tagged $a+$b', () => {})
test.skip('skipped one', () => {})
test.todo('todo one')
test('café', () => {})
test('日本 🚀', () => {})
test('σ sigma', () => {})
test('ς sigma', () => {})
test('β beta', () => {})
test('ϐ beta', () => {})
test('line\nbreak', () => {})
test('lone \ud800 surrogate', () => {})
test('quote \' " ` + "`" + `', () => {})
test('a{2}', () => {})
test('aa', () => {})
test('tab\there', () => {})
`

func runCounts(res ...jest.Results) map[string]int {
	out := map[string]int{}
	for _, r := range res {
		for _, f := range r.Files {
			for _, tc := range f.Tests {
				if tc.Status == jest.StatusPassed || tc.Status == jest.StatusFailed {
					out[jest.TestID(f.Path, tc.Name)]++
				}
			}
		}
	}
	return out
}

func projectWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := copyProject(t)
	for _, name := range []string{"broken", "math", "mixed", "slow", "text"} {
		os.Remove(filepath.Join(dir, "tests", name+".test.js"))
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, "tests", name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(dir, "out"), 0o755)
	return dir
}

func attack(t *testing.T, dir, file string, k int, cost func(name string) int64, args []string) (jest.Plan, map[string]int, map[string]int, error) {
	t.Helper()
	tests, err := jest.New(jest.Exec())
	if err != nil {
		t.Fatal(err)
	}
	whole := filepath.Join(dir, "out", "whole.json")
	runIn(t, dir, append([]string{"npx", "jest", "--json", "--outputFile=" + whole}, args...))
	wres := readResults(t, dir, whole)
	var times timing.File
	for i := range 3 {
		run := jest.Timings(time.Unix(int64(100+i), 0), true, wres)
		var total int64
		for j, u := range run.Units {
			if name, ok := strings.CutPrefix(u.Unit, file+jest.Sep); ok {
				run.Units[j].Milliseconds = cost(name)
				total += cost(name)
			}
		}
		for j, u := range run.Units {
			if u.Unit == file {
				run.Units[j].Milliseconds = total
			}
		}
		if err := times.Record(run); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := tests.Plan(t.Context(), jest.Options{Dir: dir, Args: args, Times: times, Count: k, Level: jest.LevelTest})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cut[file]) == 0 {
		return plan, runCounts(wres), nil, nil
	}
	var reps []jest.Results
	for _, s := range plan.Shards {
		for i, inv := range s.Invocations() {
			out := filepath.Join(dir, "out", fmt.Sprintf("s%d-%d.json", s.Index, i))
			argv, err := inv.Command(out, args)
			if err != nil {
				t.Fatal(err)
			}
			runIn(t, dir, argv)
			reps = append(reps, readResults(t, dir, out))
		}
	}
	return plan, runCounts(wres), runCounts(reps...), plan.Check(reps, nil)
}

func compare(t *testing.T, want, have map[string]int, checkErr error) {
	t.Helper()
	if checkErr != nil {
		t.Errorf("check: %v", checkErr)
	}
	for id, n := range want {
		if have[id] != n {
			t.Errorf("%q ran %d times, unsplit %d (check err: %v)", id, have[id], n, checkErr)
		}
	}
	for id, n := range have {
		if _, ok := want[id]; !ok {
			t.Errorf("%q ran %d times, not in unsplit", id, n)
		}
	}
}

func TestCutFileWithCaseFoldingAndMetacharacterNamesRunsEachTestOnce(t *testing.T) {
	needNode(t)
	t.Parallel()
	for _, k := range []int{2, 3, 5} {
		t.Run(fmt.Sprint(k), func(t *testing.T) {
			t.Parallel()
			dir := projectWith(t, map[string]string{"weird.test.js": weird})
			plan, want, have, err := attack(t, dir, "tests/weird.test.js", k, func(name string) int64 {
				switch {
				case strings.HasPrefix(name, "σ"):
					return 9000
				case strings.HasPrefix(name, "ς"):
					return 8999
				case strings.HasPrefix(name, "β"):
					return 7000
				case strings.HasPrefix(name, "ϐ"):
					return 6999
				}
				return 100 + int64(len(name))
			}, nil)
			if len(plan.Cut["tests/weird.test.js"]) == 0 {
				t.Fatal("the weird file should be cut")
			}
			compare(t, want, have, err)
		})
	}
}

func TestCutFileWhoseNamePatternWouldBeHugeRunsWhole(t *testing.T) {
	needNode(t)
	var b strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&b, "test('a fairly long descriptive test name that documents behaviour number %04d', () => {})\n", i)
	}
	dir := projectWith(t, map[string]string{"long.test.js": b.String()})
	plan, _, _, _ := attack(t, dir, "tests/long.test.js", 4, func(string) int64 { return 50 }, nil)
	if len(plan.Cut) != 0 || len(plan.Notes) != 1 || !strings.Contains(plan.Notes[0], "tests/long.test.js runs whole") {
		t.Fatalf("cut %v notes %v", plan.Cut, plan.Notes)
	}
	for _, s := range plan.Shards {
		for _, inv := range s.Invocations() {
			if len(inv.Pattern) > jest.MaxPatternBytes {
				t.Fatalf("pattern of %d bytes", len(inv.Pattern))
			}
		}
	}
}

func TestCutFileWithDuplicateNamesAndOnlyChecksCleanly(t *testing.T) {
	needNode(t)
	src := "test.each([1, 1, 2])('dup %i', () => {})\n" +
		"test.only('focus a', () => {})\ntest.only('focus b', () => {})\ntest('unfocused', () => {})\n"
	for i := range 6 {
		src += fmt.Sprintf("test.only('f%d', () => {})\n", i)
	}
	dir := projectWith(t, map[string]string{"dup.test.js": src})
	_, want, have, err := attack(t, dir, "tests/dup.test.js", 3, func(n string) int64 { return 100 + int64(len(n)) }, nil)
	compare(t, want, have, err)
}

func TestCutFileWithTestEachDuplicatesChecksCleanly(t *testing.T) {
	needNode(t)
	src := "test.each([1, 1, 2])('dup %i', () => {})\n"
	for i := range 6 {
		src += fmt.Sprintf("test('f%d', () => {})\n", i)
	}
	dir := projectWith(t, map[string]string{"dup.test.js": src})
	_, want, have, err := attack(t, dir, "tests/dup.test.js", 3, func(n string) int64 { return 100 + int64(len(n)) }, nil)
	compare(t, want, have, err)
}
