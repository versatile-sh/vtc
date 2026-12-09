package playwright_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/split/playwright"
)

func cachePlan() playwright.Plan {
	tests := []playwright.Test{
		{ID: "a1", Project: "alpha", File: "a.spec.ts"},
		{ID: "a2", Project: "beta", File: "a.spec.ts"},
		{ID: "b1", Project: "alpha", File: "b.spec.ts"},
		{ID: "b2", Project: "alpha", File: "b.spec.ts"},
		{ID: "c1", Project: "alpha", File: "c.spec.ts"},
	}
	return playwright.Plan{Mode: playwright.ModeList, Tests: tests, Shards: []playwright.Shard{
		{Index: 1, Count: 2, IDs: []string{"a1", "a2", "b1"}, Lines: []string{"la1", "la2", "lb1"}},
		{Index: 2, Count: 2, IDs: []string{"b2", "c1"}, Lines: []string{"lb2", "lc1"}},
	}}
}

func TestWholeCountsOnlyFilesAShardRunsCompletelyAcrossProjects(t *testing.T) {
	p := cachePlan()
	if got, want := p.Whole(0), map[string]int{"a.spec.ts": 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("shard 0 whole files %v, want %v", got, want)
	}
	if got, want := p.Whole(1), map[string]int{"c.spec.ts": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("shard 1 whole files %v, want %v", got, want)
	}
}

func TestWholeIsEmptyWhenAReplayCannotStandForTheRun(t *testing.T) {
	own := cachePlan()
	own.Mode = playwright.ModeShard
	shared := cachePlan()
	shared.Shared = []string{"beta"}
	for name, p := range map[string]playwright.Plan{"playwright shards": own, "shared project": shared} {
		if got := p.Whole(0); len(got) != 0 {
			t.Errorf("%s: whole files %v, want none", name, got)
		}
	}
}

func TestWithoutDropsTheReplayedFilesFromOneShardOnly(t *testing.T) {
	p := cachePlan()
	got := p.Without(0, map[string]bool{"a.spec.ts": true})
	if s := got.Shards[0]; !reflect.DeepEqual(s.IDs, []string{"b1"}) || !reflect.DeepEqual(s.Lines, []string{"lb1"}) {
		t.Fatalf("shard 0 after the replay: %v %v", s.IDs, s.Lines)
	}
	if !reflect.DeepEqual(got.Shards[1], p.Shards[1]) || len(p.Shards[0].IDs) != 3 {
		t.Fatalf("other shard or the original plan changed: %v %v", got.Shards[1], p.Shards[0])
	}
}

func TestFragmentTestsCountsEveryProjectAndSumsResultTime(t *testing.T) {
	fragment := json.RawMessage(`{"file":"a.spec.ts","specs":[{"tests":[{"results":[{"duration":100}]},{"results":[{"duration":50}]}]}],` +
		`"suites":[{"specs":[{"tests":[{"results":[{"duration":250}]}]}]}]}`)
	n, took, err := playwright.FragmentTests(fragment)
	if err != nil || n != 3 || took != 400*time.Millisecond {
		t.Fatalf("FragmentTests = %d, %v, %v; want 3, 400ms", n, took, err)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBrowsersReadsThePinsAndWhetherEachRevisionIsInstalled(t *testing.T) {
	root := t.TempDir()
	step := filepath.Join(root, "e2e")
	if err := os.MkdirAll(step, 0o755); err != nil {
		t.Fatal(err)
	}
	installs := filepath.Join(t.TempDir(), "browsers")
	environ := []string{"PLAYWRIGHT_BROWSERS_PATH=" + installs}
	if _, err := playwright.Browsers(step, environ); err == nil {
		t.Fatal("no browsers.json: want an error")
	}
	writeFile(t, filepath.Join(root, "node_modules", "playwright-core", "browsers.json"),
		`{"browsers":[{"name":"chromium","revision":"1200","browserVersion":"143.0.0.0"},{"name":"chromium-headless-shell","revision":"1200","browserVersion":"143.0.0.0"},{"name":"firefox","revision":"1490","browserVersion":"144.0"}]}`)
	writeFile(t, filepath.Join(installs, "chromium-1200", "INSTALLATION_COMPLETE"), "")
	writeFile(t, filepath.Join(installs, "chromium_headless_shell-1200", "INSTALLATION_COMPLETE"), "")
	writeFile(t, filepath.Join(installs, "firefox-1489", "INSTALLATION_COMPLETE"), "")
	got, err := playwright.Browsers(step, environ)
	want := map[string]string{
		"chromium":                "1200 143.0.0.0 installed",
		"chromium-headless-shell": "1200 143.0.0.0 installed",
		"firefox":                 "1490 144.0 absent",
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Browsers = %v, %v; want %v", got, err, want)
	}
	writeFile(t, filepath.Join(root, "node_modules", "playwright-core", ".local-browsers", "firefox-1490", "INSTALLATION_COMPLETE"), "")
	local, err := playwright.Browsers(step, []string{"PLAYWRIGHT_BROWSERS_PATH=0"})
	if err != nil || local["firefox"] != "1490 144.0 installed" || local["chromium"] != "1200 143.0.0.0 absent" {
		t.Fatalf("PLAYWRIGHT_BROWSERS_PATH=0 reads playwright-core/.local-browsers: %v, %v", local, err)
	}
}

func TestLockfileDigestsTheNearestLockfileAndIsEmptyWithoutOne(t *testing.T) {
	root := t.TempDir()
	step := filepath.Join(root, "e2e")
	if err := os.MkdirAll(step, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := playwright.Lockfile(step); err != nil || got != "" {
		t.Fatalf("no lockfile: %q, %v", got, err)
	}
	writeFile(t, filepath.Join(root, "package-lock.json"), `{"lockfileVersion":3}`)
	first, err := playwright.Lockfile(step)
	if err != nil || first == "" {
		t.Fatalf("lockfile: %q, %v", first, err)
	}
	writeFile(t, filepath.Join(root, "package-lock.json"), `{"lockfileVersion":3,"packages":{}}`)
	if again, err := playwright.Lockfile(step); err != nil || again == first {
		t.Fatalf("a changed lockfile kept its digest: %q, %v", again, err)
	}
}

func TestWorldChangesWithEveryFileNoSpecKeyCovers(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	step := filepath.Join(root, "e2e")
	writeFile(t, filepath.Join(root, "app", "server.mjs"), "serve(1)\n")
	writeFile(t, filepath.Join(step, "tests", "a.spec.ts"), "test('a')\n")
	writeFile(t, filepath.Join(step, "tests", "helper.ts"), "export const h = 1\n")
	writeFile(t, filepath.Join(step, "tests", "mock-server.ts"), "serve(1)\n")
	writeFile(t, filepath.Join(step, "tests", ".fixtures", "user.json"), `{"n":1}`)
	writeFile(t, filepath.Join(step, "tests", "data.json"), `{"n":1}`)
	writeFile(t, filepath.Join(step, "tests", ".shinsoku", "state"), "1\n")
	writeFile(t, filepath.Join(step, "node_modules", "x", "index.js"), "1\n")
	writeFile(t, filepath.Join(step, "tests", "global-setup.ts"), "export default 1\n")
	roots := playwright.CacheRoots{Root: "tests", TestDirs: []string{"tests"}, Global: []string{"tests/global-setup.ts"}}
	keyed := []string{"tests/a.spec.ts", "tests/helper.ts"}
	world := func() string {
		t.Helper()
		sum, err := playwright.World(step, roots, nil, keyed)
		if err != nil || sum == "" {
			t.Fatalf("World = %q, %v", sum, err)
		}
		return sum
	}
	last := world()
	writeFile(t, filepath.Join(step, "tests", "a.spec.ts"), "test('a', 2)\n")
	writeFile(t, filepath.Join(step, "tests", "helper.ts"), "export const h = 2\n")
	writeFile(t, filepath.Join(step, "tests", ".shinsoku", "state"), "2\n")
	writeFile(t, filepath.Join(step, "node_modules", "x", "index.js"), "2\n")
	if got := world(); got != last {
		t.Fatal("a keyed spec or import, vtc state or node_modules changed the world digest")
	}
	for _, c := range []struct{ what, file, body string }{
		{"an unimported webServer mock", filepath.Join(step, "tests", "mock-server.ts"), "serve(2)\n"},
		{"a file in a dot directory of the tests", filepath.Join(step, "tests", ".fixtures", "user.json"), `{"n":2}`},
		{"a global setup", filepath.Join(step, "tests", "global-setup.ts"), "export default 2\n"},
		{"test data read at run time", filepath.Join(step, "tests", "data.json"), `{"n":2}`},
		{"the app outside the step", filepath.Join(root, "app", "server.mjs"), "serve(2)\n"},
	} {
		writeFile(t, c.file, c.body)
		got := world()
		if got == last {
			t.Fatalf("%s changed and the world digest did not", c.what)
		}
		last = got
	}
}

func TestEnvNamesKeepEveryVariableButTheVolatileOnesAndOutputPaths(t *testing.T) {
	got := playwright.EnvNames([]string{
		"CI=true", "HOME=/home/x", "FOO=1", "API_URL=http://x", "PLAYWRIGHT_BROWSERS_PATH=/b", "PLAYWRIGHT_JSON_OUTPUT_FILE=/r.json",
		"PW_TEST_X=1", "PWD=/w", "SHLVL=2", "_=/usr/bin/env", "GITHUB_RUN_ID=9", "GITHUB_SHA=abc", "RUNNER_TRACKING_ID=x", "HOSTNAME=h",
	})
	want := []string{"API_URL", "CI", "FOO", "HOME", "PLAYWRIGHT_BROWSERS_PATH", "PW_TEST_X"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvNames = %v, want %v", got, want)
	}
}

func TestEnvKeyHoldsADigestOfEachValueNeverTheValue(t *testing.T) {
	a := playwright.EnvKey([]string{"FOO=secret", "SHLVL=1"})
	b := playwright.EnvKey([]string{"FOO=other", "SHLVL=2"})
	if len(a) != 1 || a["FOO"] == "" || a["FOO"] == "secret" || a["FOO"] == b["FOO"] {
		t.Fatalf("EnvKey = %v and %v: want FOO only, by a digest that differs with its value", a, b)
	}
}

func TestCacheRootsAreRelativeToTheStepDirectory(t *testing.T) {
	root, err := filepath.Abs(string(filepath.Separator) + "repo")
	if err != nil {
		t.Fatal(err)
	}
	list := strings.ReplaceAll(fixture(t, "list-serial.json"), `"/repo/`, `"`+filepath.ToSlash(root)+`/`)
	l, err := newTests(t, list, "Version 1.56.1\n").List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := playwright.CacheRootsOf(root, l)
	want := &playwright.CacheRoots{Root: "tests", TestDirs: []string{"tests"}, Global: []string{"playwright.config.ts"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CacheRootsOf = %+v, want %+v", got, want)
	}
}
