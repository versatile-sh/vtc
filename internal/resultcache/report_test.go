package resultcache_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/resultcache"
	"github.com/versatile-sh/vtc/internal/split/jest"
	"github.com/versatile-sh/vtc/internal/split/playwright"
)

type pwTest struct {
	expected, status string
	results          []string
	retry            int
}

func playwrightFragment(file, status, result string, retry int) json.RawMessage {
	return playwrightSpecs(file, pwTest{"passed", status, []string{result}, retry})
}

func playwrightSpecs(file string, tests ...pwTest) json.RawMessage {
	var specs []any
	for i, tc := range tests {
		results := []any{}
		for _, r := range tc.results {
			results = append(results, map[string]any{"duration": 12, "retry": tc.retry, "status": r, "errors": []any{}})
		}
		specs = append(specs, map[string]any{
			"title": "case " + string(rune('a'+i)), "file": file, "line": 3 + i, "column": 1,
			"tests": []any{map[string]any{"projectName": "chromium", "expectedStatus": tc.expected, "status": tc.status, "results": results}},
		})
	}
	data, _ := json.Marshal(map[string]any{"title": file, "file": file, "line": 0, "column": 0, "specs": specs, "suites": []any{}})
	return data
}

func decode(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestJestFragmentsAreRelativeAndMergeBackToTheFullReport(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a.test.js"), filepath.Join(root, "src", "b.test.js")
	fa, _ := json.Marshal(map[string]any{"name": a, "status": "passed", "message": "", "startTime": 1, "endTime": 5,
		"assertionResults": []any{map[string]any{"fullName": "a1", "status": "passed", "duration": 2}}})
	full, _ := json.Marshal(map[string]any{
		"numFailedTestSuites": 0, "numFailedTests": 0, "numPassedTestSuites": 1, "numPassedTests": 1,
		"numPendingTestSuites": 0, "numPendingTests": 0, "numRuntimeErrorTestSuites": 0, "numTodoTests": 0,
		"numTotalTestSuites": 1, "numTotalTests": 1, "startTime": 1, "success": true, "testResults": []json.RawMessage{fa},
	})
	frags, err := resultcache.Fragments(resultcache.Jest, full, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := frags["a.test.js"]; !ok || len(frags) != 1 {
		t.Fatalf("fragments %v", frags)
	}
	replayed := resultcache.Entry{Tool: resultcache.Jest, File: "src/b.test.js", Fragment: jestFragment("src/b.test.js", "passed", "passed", "pending", "todo")}
	merged, ok, err := resultcache.Merge(resultcache.Jest, full, root, []resultcache.Entry{replayed})
	if err != nil || !ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	m := decode(t, merged)
	want := map[string]float64{"numTotalTestSuites": 2, "numPassedTestSuites": 2, "numPassedTests": 2, "numPendingTests": 1, "numTodoTests": 1, "numTotalTests": 4}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
	res, err := jest.ParseResults(root, merged)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range res.Files {
		files = append(files, f.Path)
	}
	if !slices.Equal(files, []string{"a.test.js", "src/b.test.js"}) {
		t.Fatalf("files %v", files)
	}
	if names := m["testResults"].([]any); names[1].(map[string]any)["name"] != b {
		t.Fatalf("replayed name %v, want %s", names[1].(map[string]any)["name"], b)
	}
}

func TestJestMergeWithNothingRunBuildsAPassingReport(t *testing.T) {
	root := t.TempDir()
	merged, ok, err := resultcache.Merge(resultcache.Jest, nil, root, []resultcache.Entry{
		{Tool: resultcache.Jest, File: "z.test.js", Fragment: jestFragment("z.test.js", "passed", "passed", "pending")},
		{Tool: resultcache.Jest, File: "a.test.js", Fragment: jestFragment("a.test.js", "passed", "passed")},
	})
	if err != nil || !ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	m := decode(t, merged)
	if m["numTotalTestSuites"] != 2.0 || m["numPassedTestSuites"] != 2.0 || m["numPendingTests"] != 1.0 || m["success"] != true {
		t.Fatalf("report %v", m)
	}
	res, err := jest.ParseResults(root, merged)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 2 || res.Files[0].Path != "a.test.js" {
		t.Fatalf("files %+v", res.Files)
	}
}

func TestMergeKeepsAFailedLiveRunFailedAndRefusesADoubleRun(t *testing.T) {
	root := t.TempDir()
	failed, _ := json.Marshal(map[string]any{"success": false, "numTotalTestSuites": 1, "testResults": []any{
		map[string]any{"name": filepath.Join(root, "a.test.js"), "status": "failed", "assertionResults": []any{}},
	}})
	_, ok, err := resultcache.Merge(resultcache.Jest, failed, root, []resultcache.Entry{jestEntry("b.test.js")})
	if err != nil || ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	if _, _, err := resultcache.Merge(resultcache.Jest, failed, root, []resultcache.Entry{jestEntry("a.test.js")}); err == nil {
		t.Fatal("a file that both ran and was replayed merged")
	}
}

func TestPlaywrightMergeAddsStatsAndReadsBack(t *testing.T) {
	live, _ := json.Marshal(map[string]any{
		"config": map[string]any{"rootDir": "/r", "version": "1.50.0", "projects": []any{}},
		"suites": []json.RawMessage{playwrightFragment("b.spec.ts", "expected", "passed", 0)},
		"errors": []any{},
		"stats":  map[string]any{"startTime": "2026-01-01T00:00:00Z", "duration": 50, "expected": 1, "skipped": 0, "unexpected": 0, "flaky": 0},
	})
	frags, err := resultcache.Fragments(resultcache.Playwright, live, "/r")
	if err != nil || len(frags) != 1 {
		t.Fatalf("fragments %v err %v", frags, err)
	}
	merged, ok, err := resultcache.Merge(resultcache.Playwright, live, "/r", []resultcache.Entry{
		{Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightFragment("a.spec.ts", "expected", "passed", 0)},
		{Tool: resultcache.Playwright, File: "c.spec.ts", Fragment: playwrightSpecs("c.spec.ts",
			pwTest{"passed", "expected", []string{"passed"}, 0}, pwTest{"skipped", "skipped", []string{"skipped"}, 0})},
	})
	if err != nil || !ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	m := decode(t, merged)
	stats := m["stats"].(map[string]any)
	if stats["expected"] != 3.0 || stats["skipped"] != 1.0 || stats["unexpected"] != 0.0 {
		t.Fatalf("stats %v", stats)
	}
	var order []string
	for _, s := range m["suites"].([]any) {
		order = append(order, s.(map[string]any)["file"].(string))
	}
	if !slices.Equal(order, []string{"a.spec.ts", "b.spec.ts", "c.spec.ts"}) {
		t.Fatalf("order %v", order)
	}
	rep, err := playwright.ReadReport(merged)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 4 {
		t.Fatalf("results %+v", rep.Results)
	}
}

func TestJestFragmentsNameAReportOfRealPathsUnderALinkedRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on windows")
	}
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	fa, _ := json.Marshal(map[string]any{"name": filepath.Join(real, "a.test.js"), "status": "passed", "message": "", "startTime": 1, "endTime": 5,
		"assertionResults": []any{map[string]any{"fullName": "a1", "status": "passed", "duration": 2}}})
	full, _ := json.Marshal(map[string]any{"numTotalTestSuites": 1, "success": true, "testResults": []json.RawMessage{fa}})
	frags, err := resultcache.Fragments(resultcache.Jest, full, link)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := frags["a.test.js"]; !ok || len(frags) != 1 {
		t.Fatalf("fragments of a real-path report under a linked root: %v", frags)
	}
}

func TestFragmentsRefuseAFileThatAppearsTwice(t *testing.T) {
	twice, _ := json.Marshal(map[string]any{
		"config": map[string]any{}, "errors": []any{},
		"suites": []json.RawMessage{playwrightFragment("a.spec.ts", "expected", "passed", 0), playwrightFragment("a.spec.ts", "unexpected", "failed", 0)},
	})
	if _, err := resultcache.Fragments(resultcache.Playwright, twice, "/r"); err == nil {
		t.Fatal("a file with two suites split without error")
	}
	root := t.TempDir()
	name := filepath.Join(root, "a.test.js")
	jestTwice, _ := json.Marshal(map[string]any{"testResults": []any{map[string]any{"name": name}, map[string]any{"name": name}}})
	if _, err := resultcache.Fragments(resultcache.Jest, jestTwice, root); err == nil {
		t.Fatal("a Jest file listed twice split without error")
	}
}

func TestPlaywrightMergeWithNothingRunPasses(t *testing.T) {
	merged, ok, err := resultcache.Merge(resultcache.Playwright, nil, "/r", []resultcache.Entry{
		{Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightFragment("a.spec.ts", "expected", "passed", 0)},
	})
	if err != nil || !ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	if _, err := playwright.ReadReport(merged); err != nil {
		t.Fatal(err)
	}
}

func TestMergeKeepsHTMLCharactersVerbatim(t *testing.T) {
	merged, _, err := resultcache.Merge(resultcache.Jest, nil, t.TempDir(), []resultcache.Entry{
		{Tool: resultcache.Jest, File: "a&b.test.js", Fragment: jestFragment("a&b.test.js", "passed", "passed")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(merged) || !bytes.Contains(merged, []byte("a&b.test.js")) {
		t.Fatalf("merged %s", merged)
	}
}
