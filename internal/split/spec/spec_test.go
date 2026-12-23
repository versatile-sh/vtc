package spec_test

import (
	"context"
	"errors"
	"fmt"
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
		"the option join is not one":   set("join", ""),
		`the unit "class"`:             set("unit", "class"),
		"specs from list, not from":    set("unit", "name"),
		"holds {} 0 times":             set("each", "--tests"),
		"holds {} 2 times":             set("each", "{}={}"),
		"quotes in each":               set("each", `--tests "{}"`),
		"open brace":                   set("files", "tests/*.{js,ts"),
		"holds a range":                set("files", "tests/{1..3}.py"),
		"cannot be evaluated":          set("files", "tests/!(a).py"),
		"empty or absolute":            set("files", "/tests/*.py"),
		"start with the exclusion":     set("files", "!tests/a.py"),
		"max-failed is not a number":   set("max-failed", "-1"),
		"max-flaky is not a number":    set("max-flaky", "a few"),
		`the process "test"`:           set("process", "test"),
		"max-failures is not a number": set("max-failures", "0"),
		"max-failures for a command that gets every spec of the shard at once": set("max-failures", "1"),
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
		{[]string{"e2e/{deep/er,manual}/*.cy.*"}, []string{"e2e/deep/er/c.cy.tsx", "e2e/manual/d.cy.js"}},
		{[]string{"e2e/@(deep|manual)/**/*.cy.*"}, []string{"e2e/deep/er/c.cy.tsx", "e2e/manual/d.cy.js"}},
		{[]string{"e2e/deep/er/c.cy.tsx", "x.cy.js"}, []string{"e2e/deep/er/c.cy.tsx", "x.cy.js"}},
	} {
		if got := listed(t, dir, c.patterns...); !slices.Equal(got, c.want) {
			t.Errorf("%v: got %v, want %v", c.patterns, got, c.want)
		}
		if got := listed(t, dir, append(c.patterns, "*.none")...); !slices.Equal(got, c.want) {
			t.Errorf("%v, and a glob that reads every folder: got %v, want %v", c.patterns, got, c.want)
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
	if got, want := listed(t, dir, "e2e/shared/*.cy.js"), []string{"e2e/shared/a.cy.js"}; !slices.Equal(got, want) {
		t.Errorf("a glob that starts in a linked folder: got %v, want %v", got, want)
	}
}

func TestFilesReadOnlyTheFoldersWhereTheirGlobsStart(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"app/e2e/a.cy.js": "", "app/data/secret/x": "", "data/x": ""})
	for _, closed := range []string{"app/data/secret", "data"} {
		if err := os.Chmod(filepath.Join(dir, closed), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, closed), 0o700) })
	}
	if got, want := listed(t, dir, "app/e2e/**/*.cy.js"), []string{"app/e2e/a.cy.js"}; !slices.Equal(got, want) {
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
		"\n":                                 "printed nothing",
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
	refused(t, err, `",", which join puts between specs`)
	_, err = parse(t, spec.Cypress, nil).List(t.Context(), dir, nil)
	refused(t, err, "reads as a pattern")
}

func TestOneShardNeverPassesTheLimitOfACommandLine(t *testing.T) {
	many := make([]string, 3000)
	for i := range many {
		many[i] = strings.Repeat("d", 50) + "/x.py"
	}
	if _, err := parse(t, spec.Name, generic(nil)).ShardCommand("vtc", many, nil); err != nil {
		t.Errorf("one word per spec holds 170 KB: %v", err)
	}
	for _, o := range []spec.Options{
		parse(t, spec.Name, generic(func(m map[string][]string) { m["join"] = []string{"comma"} })),
		parse(t, spec.Name, generic(func(m map[string][]string) { m["each"] = []string{"--only=" + strings.Repeat("x", 200) + "/{}"} })),
		parse(t, spec.Cypress, nil),
	} {
		_, err := o.ShardCommand("vtc", many, nil)
		refused(t, err, "plan more shards")
		_, err = o.ShardCommand("vtc", nil, nil)
		refused(t, err, "a shard with no spec")
	}
}

func named(t *testing.T, change func(map[string][]string)) spec.Options {
	t.Helper()
	given := map[string][]string{"unit": {"name"}, "list": {"print"}, "command": {"run {specs} {results}"}}
	if change != nil {
		change(given)
	}
	return parse(t, spec.Name, given)
}

func TestEachAndJoinWriteTheSpecsOfAShard(t *testing.T) {
	for _, c := range []struct{ each, join, want string }{
		{"{}", "space", `shop.CartTest 'shop.Cart$Inner'`},
		{"--tests {}", "space", `--tests shop.CartTest --tests 'shop.Cart$Inner'`},
		{" -t={}  -v ", "space", `-t=shop.CartTest -v '-t=shop.Cart$Inner' -v`},
		{"{}", "comma", `'shop.CartTest,shop.Cart$Inner'`},
		{"Name~{}.", "|", `'Name~shop.CartTest.|Name~shop.Cart$Inner.'`},
		{"binary_id(={})", " | ", `'binary_id(=shop.CartTest) | binary_id(=shop.Cart$Inner)'`},
		{`"{}"`, " ", `'"shop.CartTest" "shop.Cart$Inner"'`},
	} {
		o := named(t, func(m map[string][]string) { m["each"], m["join"] = []string{c.each}, []string{c.join} })
		got, err := o.ShardCommand("vtc", []string{"shop.CartTest", "shop.Cart$Inner"}, nil)
		if want := "; (run " + c.want + ` "$vtc_d"` + "\n); "; err != nil || !strings.Contains(got, want) {
			t.Errorf("each %q join %q: want %s in\n%s, %v", c.each, c.join, want, got, err)
		}
	}
}

func TestAListOfNamesIsTakenAsPrinted(t *testing.T) {
	list := func(o spec.Options, out string) ([]spec.File, error) {
		return o.List(t.Context(), t.TempDir(), func(context.Context, string, string) ([]byte, error) { return []byte(out), nil })
	}
	files, err := list(named(t, nil), "shop.Cart$Inner\r\n../shop::cart\nshop/Cart Test\n")
	if err != nil || !slices.Equal(files, []spec.File{{Path: "../shop::cart"}, {Path: "shop.Cart$Inner"}, {Path: "shop/Cart Test"}}) {
		t.Errorf("got %v, %v", files, err)
	}
	for _, c := range []struct{ join, out, want string }{
		{"space", "", "printed nothing"},
		{"space", "a\n\nb\n", "printed an empty name"},
		{"space", "a\na\n", "names a twice"},
		{"space", "a.B$C\na/B::C\n", "the names a.B$C and a/B::C, which JUnit classes cannot tell apart"},
		{"space", "-a\n", "read as an option"},
		{"space", "    a\n", "a blank at its start or end"},
		{"space", "a\tb\n", "a control character"},
		{"space", "a\xff\n", "not UTF-8"},
		{"comma", "a,b\n", `",", which join puts between specs`},
		{" | ", "a | b\n", `" | ", which join puts between specs`},
		{"::", "a:\n", `"::", which join puts between specs`},
	} {
		_, err := list(named(t, func(m map[string][]string) { m["join"] = []string{c.join} }), c.out)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "(fix: ") {
			t.Errorf("join %q, %q: want an error with a fix that says %q, got %v", c.join, c.out, c.want, err)
		}
	}
}

func TestAPackedListingReadsBackTheSame(t *testing.T) {
	many := []string{"it's $HOME", "é"}
	for i := range 30000 {
		many = append(many, fmt.Sprintf("com.example.shop.p%d.Test%x", i%97, i*7919))
	}
	packed, err := spec.Pack(many)
	if err != nil || len(packed) < 2 {
		t.Fatalf("a listing over one word must take more than one, got %d, %v", len(packed), err)
	}
	if got, err := spec.Unpack(packed); err != nil || !slices.Equal(got, many) {
		t.Errorf("got %d of %d specs, %v", len(got), len(many), err)
	}
	for _, bad := range [][]string{{"?"}, {packed[0]}, nil} {
		_, err := spec.Unpack(bad)
		refused(t, err, "a listing that cannot be read")
	}
	_, err = spec.Collector("gotest", "{}")
	refused(t, err, "vtc did not write")
}
