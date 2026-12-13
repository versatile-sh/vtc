package resultcache_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/versatile-sh/vtc/internal/resultcache"
)

func jestFacts() resultcache.Facts {
	return resultcache.Facts{
		Tool: resultcache.Jest, Version: "30.0.0", Config: "c1", Lockfile: "l1", Runtime: "v22.1.0",
		Env: map[string]string{"CI": "true", "TZ": "UTC"}, Args: []string{"--ci", "--runInBand"},
	}
}

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func key(t *testing.T, root string, f resultcache.Facts, file string, in resultcache.Inputs) string {
	t.Helper()
	k, err := resultcache.NewKeyer(root, f)
	if err != nil {
		t.Fatal(err)
	}
	got, err := k.Key(file, in)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestKeyIsStableAcrossInputOrderAndAbsolutePaths(t *testing.T) {
	root := project(t, map[string]string{"a.test.js": "t", "src/x.js": "x", "src/y.js": "y"})
	a := key(t, root, jestFacts(), "a.test.js", resultcache.Inputs{Files: []string{"src/x.js", "src/y.js"}, Complete: true})
	b := key(t, root, jestFacts(), filepath.Join(root, "a.test.js"), resultcache.Inputs{Files: []string{filepath.Join(root, "src/y.js"), "src/x.js", "src/x.js"}, Complete: true})
	if a != b || len(a) != 64 {
		t.Fatalf("keys %s %s", a, b)
	}
}

func TestKeyIsTheSameInAnotherCheckoutOfTheSameContent(t *testing.T) {
	files := map[string]string{"a.test.js": "t", "src/x.js": "x"}
	in := resultcache.Inputs{Files: []string{"src/x.js"}, Complete: true}
	first := key(t, project(t, files), jestFacts(), "a.test.js", in)
	second := key(t, project(t, files), jestFacts(), "a.test.js", in)
	if first != second {
		t.Fatal("two checkouts of the same content give different keys")
	}
}

func TestEveryInputAndFactChangesTheKey(t *testing.T) {
	root := project(t, map[string]string{"a.test.js": "t", "b.test.js": "t", "src/x.js": "x", "src/z.js": "z"})
	in := resultcache.Inputs{Files: []string{"src/x.js"}, Complete: true}
	base := key(t, root, jestFacts(), "a.test.js", in)
	changes := map[string]func() string{
		"file": func() string { return key(t, root, jestFacts(), "b.test.js", in) },
		"input": func() string {
			return key(t, root, jestFacts(), "a.test.js", resultcache.Inputs{Files: []string{"src/z.js"}, Complete: true})
		},
		"version": func() string {
			f := jestFacts()
			f.Version = "30.0.1"
			return key(t, root, f, "a.test.js", in)
		},
		"config": func() string {
			f := jestFacts()
			f.Config = "c2"
			return key(t, root, f, "a.test.js", in)
		},
		"lockfile": func() string {
			f := jestFacts()
			f.Lockfile = "l2"
			return key(t, root, f, "a.test.js", in)
		},
		"runtime": func() string {
			f := jestFacts()
			f.Runtime = "v24.0.0"
			return key(t, root, f, "a.test.js", in)
		},
		"env": func() string {
			f := jestFacts()
			f.Env = map[string]string{"CI": "true", "TZ": "America/Sao_Paulo"}
			return key(t, root, f, "a.test.js", in)
		},
		"args": func() string {
			f := jestFacts()
			f.Args = []string{"--ci"}
			return key(t, root, f, "a.test.js", in)
		},
	}
	for name, change := range changes {
		if change() == base {
			t.Errorf("changing the %s left the key as it was", name)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "src/x.js"), []byte("x2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if key(t, root, jestFacts(), "a.test.js", in) == base {
		t.Error("changing the content of an input left the key as it was")
	}
}

func TestKeyFailsClosed(t *testing.T) {
	root := project(t, map[string]string{"a.test.js": "t", "src/x.js": "x"})
	outside := project(t, map[string]string{"o.js": "o"})
	k, err := resultcache.NewKeyer(root, jestFacts())
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		file string
		in   resultcache.Inputs
	}{
		"incomplete graph": {"a.test.js", resultcache.Inputs{Files: []string{"src/x.js"}}},
		"missing input":    {"a.test.js", resultcache.Inputs{Files: []string{"src/gone.js"}, Complete: true}},
		"missing file":     {"gone.test.js", resultcache.Inputs{Complete: true}},
		"outside root":     {"a.test.js", resultcache.Inputs{Files: []string{filepath.Join(outside, "o.js")}, Complete: true}},
		"parent path":      {"a.test.js", resultcache.Inputs{Files: []string{"../o.js"}, Complete: true}},
	}
	for name, c := range cases {
		if _, err := k.Key(c.file, c.in); !errors.Is(err, resultcache.ErrUncacheable) {
			t.Errorf("%s: err %v", name, err)
		}
	}
}

func TestBypassRefusesRunsThatWriteOrRepeat(t *testing.T) {
	jest := func(env map[string]string, args ...string) resultcache.Facts {
		return resultcache.Facts{Tool: resultcache.Jest, Env: env, Args: args}
	}
	pw := func(args ...string) resultcache.Facts {
		return resultcache.Facts{Tool: resultcache.Playwright, Args: args}
	}
	ci := map[string]string{"CI": "true"}
	refused := map[string]resultcache.Facts{
		"jest -u":               jest(ci, "-u"),
		"jest updateSnapshot":   jest(ci, "--updateSnapshot"),
		"jest cluster":          jest(ci, "-iu"),
		"jest coverage":         jest(ci, "--coverage"),
		"jest watch":            jest(ci, "--watchAll"),
		"jest ci=false":         jest(ci, "--ci=false"),
		"jest no-ci":            jest(ci, "--no-ci"),
		"jest outside ci":       jest(nil),
		"jest CI=false":         jest(map[string]string{"CI": "false"}),
		"playwright -u":         pw("-u"),
		"playwright update":     pw("--update-snapshots", "all"),
		"playwright retries":    pw("--retries", "2"),
		"playwright retries=":   pw("--retries=1"),
		"playwright repeat":     pw("--repeat-each=3"),
		"playwright lastFailed": pw("--last-failed"),
		"playwright ui":         pw("--ui"),
		"playwright -x":         pw("-x"),
		"playwright maxFail":    pw("--max-failures", "1"),
		"playwright maxFail=":   pw("--max-failures=3"),
		"config stop after":     {Tool: resultcache.Playwright, StopAfter: 1},
		"jest bail":             jest(ci, "--bail"),
		"jest bail=2":           jest(ci, "--bail=2"),
		"jest -b":               jest(ci, "-b"),
		"jest cluster b":        jest(ci, "-ib"),
		"jest config bail":      {Tool: resultcache.Jest, Env: ci, StopAfter: 1},
		"unknown tool":          {Tool: "mocha"},
	}
	for name, f := range refused {
		if resultcache.Bypass(f) == "" {
			t.Errorf("%s: not refused", name)
		}
	}
	allowed := map[string]resultcache.Facts{
		"jest --ci":            jest(nil, "--ci"),
		"jest CI env":          jest(ci, "-i", "-t", "updates"),
		"jest coverage=false":  jest(ci, "--coverage=false"),
		"playwright plain":     pw("--project", "chromium"),
		"playwright retries 0": pw("--retries", "0"),
		"playwright none":      pw("--update-snapshots=none"),
		"playwright maxFail 0": pw("--max-failures=0"),
		"jest bail=0":          jest(ci, "--bail=0"),
	}
	for name, f := range allowed {
		if reason := resultcache.Bypass(f); reason != "" {
			t.Errorf("%s: refused: %s", name, reason)
		}
	}
}

func TestNewKeyerNeedsEveryFact(t *testing.T) {
	root := t.TempDir()
	missing := jestFacts()
	missing.Lockfile = ""
	if _, err := resultcache.NewKeyer(root, missing); !errors.Is(err, resultcache.ErrUncacheable) {
		t.Errorf("no lockfile: err %v", err)
	}
	pw := resultcache.Facts{Tool: resultcache.Playwright, Version: "1.50.0", Config: "c", Lockfile: "l", Runtime: "v22"}
	if _, err := resultcache.NewKeyer(root, pw); !errors.Is(err, resultcache.ErrUncacheable) {
		t.Errorf("no browsers: err %v", err)
	}
	pw.Browsers = map[string]string{"chromium": "131.0"}
	if _, err := resultcache.NewKeyer(root, pw); err != nil {
		t.Errorf("full playwright facts: %v", err)
	}
}

func TestSnapshotsBesideTheFileChangeTheKey(t *testing.T) {
	pwFacts := resultcache.Facts{Tool: resultcache.Playwright, Version: "1.50.0", Config: "c", Lockfile: "l", Runtime: "v22", Browsers: map[string]string{"chromium": "131.0"}}
	cases := map[string]struct {
		facts    resultcache.Facts
		file     string
		snapshot string
	}{
		"jest":       {jestFacts(), "src/a.test.js", "src/__snapshots__/a.test.js.snap"},
		"playwright": {pwFacts, "e2e/a.spec.ts", "e2e/a.spec.ts-snapshots/home-chromium-linux.png"},
	}
	for name, c := range cases {
		root := project(t, map[string]string{c.file: "t", c.snapshot: "s1"})
		in := resultcache.Inputs{Complete: true}
		with := key(t, root, c.facts, c.file, in)
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(c.snapshot)), []byte("s2"), 0o644); err != nil {
			t.Fatal(err)
		}
		edited := key(t, root, c.facts, c.file, in)
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(c.snapshot))); err != nil {
			t.Fatal(err)
		}
		removed := key(t, root, c.facts, c.file, in)
		if with == edited || edited == removed || with == removed {
			t.Errorf("%s: keys %s %s %s", name, with, edited, removed)
		}
	}
}

func TestEnvNamesKeepEveryVariableButTheVolatileOnesAndOutputPaths(t *testing.T) {
	got := resultcache.EnvNames([]string{
		"CI=true", "HOME=/home/x", "FOO=1", "API_URL=http://x", "PLAYWRIGHT_BROWSERS_PATH=/b", "PLAYWRIGHT_JSON_OUTPUT_FILE=/r.json",
		"JEST_JUNIT_OUTPUT_DIR=/j", "PW_TEST_X=1", "PWD=/w", "SHLVL=2", "_=/usr/bin/env", "GITHUB_RUN_ID=9", "GITHUB_SHA=abc",
		"RUNNER_TRACKING_ID=x", "HOSTNAME=h",
	})
	want := []string{"API_URL", "CI", "FOO", "HOME", "PLAYWRIGHT_BROWSERS_PATH", "PW_TEST_X"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("EnvNames = %v, want %v", got, want)
	}
}

func TestEnvKeyKeepsRunShapingValuesAndDigestsEveryOtherValue(t *testing.T) {
	a := resultcache.EnvKey([]string{"CI=true", "FOO=secret", "SHLVL=1"})
	b := resultcache.EnvKey([]string{"CI=true", "FOO=other", "SHLVL=2"})
	if len(a) != 2 || a["CI"] != "true" || a["FOO"] == "" || a["FOO"] == "secret" || a["FOO"] == b["FOO"] {
		t.Fatalf("EnvKey = %v and %v: want CI as it is and FOO by a digest that differs with its value", a, b)
	}
	if reason := resultcache.Bypass(resultcache.Facts{Tool: resultcache.Jest, Env: a}); reason != "" {
		t.Fatalf("a CI run keyed by EnvKey bypasses the cache: %s", reason)
	}
}

func TestAJestKeyMissesWhenAVariableATestMayReadChanges(t *testing.T) {
	facts := func(environ ...string) resultcache.Facts {
		return resultcache.Facts{Tool: resultcache.Jest, Version: "30.0.0", Runtime: "v24.0.0 x64", Env: resultcache.EnvKey(environ), Args: []string{"--ci"}}
	}
	same := func(a, b resultcache.Facts) bool {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return string(x) == string(y)
	}
	base := facts("CI=true", "API_URL=http://a", "GITHUB_RUN_ID=1", "SHLVL=1")
	if !same(base, facts("CI=true", "API_URL=http://a", "GITHUB_RUN_ID=2", "SHLVL=3")) {
		t.Fatal("only volatile variables changed and the facts differ")
	}
	if same(base, facts("CI=true", "API_URL=http://b", "GITHUB_RUN_ID=1", "SHLVL=1")) {
		t.Fatal("API_URL, which a test may read, changed and the facts did not")
	}
}
