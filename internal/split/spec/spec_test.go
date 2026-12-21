package spec_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func generic(change func(map[string][]string)) map[string][]string {
	given := map[string][]string{"files": {"tests/**/test_*.py"}, "command": {"pytest {specs} --junitxml={results}/junit.xml"}}
	if change != nil {
		change(given)
	}
	return given
}

func parse(t *testing.T, by string, given map[string][]string) spec.Options {
	t.Helper()
	o, err := spec.ParseOptions(by, nil, given)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func refused(t *testing.T, err error, want string) {
	t.Helper()
	if !errors.Is(err, spec.ErrInvalidInput) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "(fix: ") {
		t.Errorf("want a refusal that says %q and names a fix, got %v", want, err)
	}
}

func TestOptionsThatCannotShardAreRefusedWithAFix(t *testing.T) {
	set := func(key string, vals ...string) func(map[string][]string) {
		return func(m map[string][]string) { m[key] = vals }
	}
	for want, change := range map[string]func(map[string][]string){
		"no command":                   func(m map[string][]string) { delete(m, "command") },
		"{specs} 0 times":              set("command", "pytest --junitxml={results}/a.xml"),
		"{specs} 2 times":              set("command", "pytest {specs} {specs} --junitxml={results}/a.xml"),
		"{results} 0 times":            set("command", "pytest {specs}"),
		"{specs} inside quotes":        set("command", `pytest "{specs}" --junitxml={results}/a.xml`),
		"{results} inside quotes":      set("command", `pytest {specs} '--junitxml={results}/a.xml'`),
		"one of files and list":        set("list", "ls tests"),
		"needs one of files":           func(m map[string][]string) { delete(m, "files") },
		`unknown spec option "shared"`: set("shared", "x"),
		"overhead is not a duration":   set("overhead", "ten"),
		`the join "colon"`:             set("join", "colon"),
		"open brace":                   set("files", "tests/*.{js,ts"),
		"holds a range":                set("files", "tests/{1..3}.py"),
		"cannot be evaluated":          set("files", "tests/!(a).py"),
		"empty or absolute":            set("files", "/tests/*.py"),
		"start with the exclusion":     set("files", "!tests/a.py"),
	} {
		_, err := spec.ParseOptions(spec.Name, nil, generic(change))
		refused(t, err, want)
	}
}

func TestCypressArgumentsAShardCannotHonourAreRefused(t *testing.T) {
	for _, arg := range []string{"--spec", "--spec=a.cy.js", "-s", "-sa.cy.js", "--shard", "--workers=2", "--parallel", "--record", "--group", "--ci-build-id", "--no-exit",
		"--auto-cancel-after-failures=1", "--project", "-P", "--key", "--tag"} {
		_, err := spec.ParseOptions(spec.Cypress, nil, map[string][]string{"args": {arg}})
		refused(t, err, "the Cypress argument "+arg)
	}
	_, err := spec.ParseOptions(spec.Cypress, nil, map[string][]string{"args": {"--config", "screenshotsFolder=shots"}})
	refused(t, err, "sets screenshotsFolder")
	_, err = spec.ParseOptions(spec.Cypress, nil, map[string][]string{"args": {"--component"}})
	refused(t, err, "--component without files")
	_, err = spec.ParseOptions(spec.Cypress, nil, map[string][]string{"command": {"x"}})
	refused(t, err, `unknown cypress option "command"`)
	_, err = spec.ParseOptions(spec.Cypress, []string{"npx cypress run"}, map[string][]string{"args": {"--browser", "chrome"}})
	refused(t, err, "set run: npx cypress run --browser chrome")
	if _, err = spec.ParseOptions(spec.Cypress, []string{"npx cypress run --browser chrome"}, map[string][]string{"args": {"--browser", "chrome"}}); err != nil {
		t.Error(err)
	}
}

func listed(t *testing.T, dir string, patterns ...string) []string {
	t.Helper()
	files, err := parse(t, spec.Name, generic(func(m map[string][]string) { m["files"] = patterns })).List(t.Context(), dir, nil)
	if err != nil {
		t.Fatalf("%v: %v", patterns, err)
	}
	return spec.Paths(files)
}

func TestFilesListTheSpecsTheirGlobsSelect(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"e2e/a.cy.js": "", "e2e/b.cy.ts": "", "e2e/deep/er/c.cy.tsx": "", "e2e/manual/d.cy.js": "", "e2e/help.js": "", "x.cy.js": "",
		"node_modules/p/e2e/n.cy.js": "", ".vtc/e2e/v.cy.js": "", "e2e/[id].cy.js": "", "e2e/.hidden.cy.js": ""})
	for _, c := range []struct {
		patterns, want []string
	}{
		{[]string{"e2e/**/*.cy.{js,jsx,ts,tsx}", "!e2e/manual/**"}, []string{"e2e/.hidden.cy.js", "e2e/[id].cy.js", "e2e/a.cy.js", "e2e/b.cy.ts", "e2e/deep/er/c.cy.tsx"}},
		{[]string{"e2e/**/*.cy.js", "!e2e/**", "e2e/a.cy.js"}, []string{"e2e/a.cy.js"}},
		{[]string{"./e2e/?.cy.@(js|ts)"}, []string{"e2e/a.cy.js", "e2e/b.cy.ts"}},
		{[]string{"e2e/[!b].cy.*"}, []string{"e2e/a.cy.js"}},
		{[]string{`e2e/\[id\].cy.js`}, []string{"e2e/[id].cy.js"}},
		{[]string{"**/*.cy.js", "!e2e/**"}, []string{"x.cy.js"}},
		{[]string{"node_modules/**/*.cy.js"}, []string{"node_modules/p/e2e/n.cy.js"}},
		{[]string{"e2e/deep/"}, []string{"e2e/deep/er/c.cy.tsx"}},
	} {
		if got := listed(t, dir, c.patterns...); !slices.Equal(got, c.want) {
			t.Errorf("%v: got %v, want %v", c.patterns, got, c.want)
		}
	}
	_, err := parse(t, spec.Name, generic(nil)).List(t.Context(), dir, nil)
	if !errors.Is(err, spec.ErrNoSpecs) || !strings.Contains(err.Error(), "(fix: ") {
		t.Errorf("globs that select nothing must be an error with a fix, got %v", err)
	}
}

func TestFilesFollowLinkedFoldersOnce(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"shared/a.cy.js": "", "e2e/b.cy.js": ""})
	if err := os.Symlink(filepath.Join(dir, "shared"), filepath.Join(dir, "e2e", "shared")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "e2e"), filepath.Join(dir, "e2e", "loop")); err != nil {
		t.Fatal(err)
	}
	if got, want := listed(t, dir, "e2e/**/*.cy.js"), []string{"e2e/b.cy.js", "e2e/shared/a.cy.js"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestAListCommandMustPrintEachSpecOnce(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"spec/a_spec.rb": "aa", "spec/b_spec.rb": "", "-x_spec.rb": ""})
	o := parse(t, spec.Name, map[string][]string{"list": {"print"}, "command": {"rspec {specs} --out {results}/a.xml"}})
	prints := func(out string, err error) spec.Shell {
		return func(context.Context, string, string) ([]byte, error) { return []byte(out), err }
	}
	files, err := o.List(t.Context(), dir, prints("./spec/b_spec.rb\r\n\n"+filepath.Join(dir, "spec", "a_spec.rb")+"\n", nil))
	if err != nil || !slices.Equal(files, []spec.File{{Path: "spec/a_spec.rb", Size: 2}, {Path: "spec/b_spec.rb"}}) {
		t.Errorf("got %v, %v", files, err)
	}
	for out, want := range map[string]string{
		"spec/a_spec.rb\n./spec/a_spec.rb\n": "twice",
		"Loading...\nspec/a_spec.rb\n":       `printed "Loading..."`,
		"../out_spec.rb\n":                   "leaves the folder",
		"-x_spec.rb\n":                       "read as an option",
		"\n":                                 "no spec file",
	} {
		if _, err := o.List(t.Context(), dir, prints(out, nil)); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "(fix: ") {
			t.Errorf("%q: want an error with a fix that says %q, got %v", out, want, err)
		}
	}
	if _, err := o.List(t.Context(), dir, prints("spec/a_spec.rb\n", errors.New("exit 3"))); err == nil || !strings.Contains(err.Error(), "exit 3") {
		t.Errorf("a list command that fails must fail the listing, got %v", err)
	}
}

func TestPathsTheRunnerWouldMisreadAreRefused(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"tests/a,b.py": "", "cypress/e2e/[id].cy.js": ""})
	comma := parse(t, spec.Name, generic(func(m map[string][]string) { m["files"], m["join"] = []string{"tests/*"}, []string{"comma"} }))
	_, err := comma.List(t.Context(), dir, nil)
	refused(t, err, "a comma")
	_, err = parse(t, spec.Cypress, nil).List(t.Context(), dir, nil)
	refused(t, err, "reads as a pattern")
}

func TestOneShardNeverPassesTheLimitOfACommandLine(t *testing.T) {
	many := make([]string, 3000)
	for i := range many {
		many[i] = strings.Repeat("d", 50) + "/x.py"
	}
	if _, err := parse(t, spec.Name, generic(nil)).ShardCommand("vtc", many); err != nil {
		t.Errorf("one word per spec holds 170 KB: %v", err)
	}
	_, err := parse(t, spec.Name, generic(func(m map[string][]string) { m["join"] = []string{"comma"} })).ShardCommand("vtc", many)
	refused(t, err, "plan more shards")
	_, err = parse(t, spec.Cypress, nil).ShardCommand("vtc", many)
	refused(t, err, "plan more shards")
}
