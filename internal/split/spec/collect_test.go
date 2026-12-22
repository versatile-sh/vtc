package spec_test

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

func collect(t *testing.T, planned []string, docs ...string) (spec.Results, error) {
	t.Helper()
	return collectOf(t, parse(t, spec.Name, generic(nil)), planned, planned, docs...)
}

func collectOf(t *testing.T, o spec.Options, listed, planned []string, docs ...string) (spec.Results, error) {
	t.Helper()
	dir, results := t.TempDir(), t.TempDir()
	at := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(dir), "/")}
	for i, d := range docs {
		d = strings.NewReplacer("ROOT", filepath.ToSlash(dir), "URL", at.String()).Replace(d)
		write(t, results, map[string]string{filepath.Join("deep", string(rune('a'+i))+".xml"): d})
	}
	return o.Collect(dir, results, dir, planned, listed)
}

func names(r spec.Results) []string {
	var out []string
	for _, s := range r.Specs {
		for _, one := range s.Tests {
			out = append(out, spec.TestName(s.Path, one)+"="+one.Result)
		}
	}
	return out
}

func TestEveryWayACaseNamesItsSpec(t *testing.T) {
	for name, c := range map[string]struct{ spec, doc string }{
		"file of the case":        {"spec/a_spec.rb", `<testsuite><testcase classname="x" name="t" file="./spec/a_spec.rb"/></testsuite>`},
		"absolute file":           {"spec/a_spec.rb", `<testsuite><testcase name="t" file="ROOT/spec/a_spec.rb"/></testsuite>`},
		"file of the suite":       {"e2e/a.js", `<testsuites><testsuite name="x" file="e2e/a.js"><testcase name="t"/></testsuite></testsuites>`},
		"file URL in a property":  {"e2e/a.js", `<testsuites><testsuite name="x"><properties><property name="file" value="URL/e2e/a.js"/></properties><testcase name="t"/></testsuite></testsuites>`},
		"file URL from here":      {"e2e/a.js", `<testsuites><testsuite name="x"><properties><property name="file" value="file://./e2e/a.js"/></properties><testcase name="t"/></testsuite></testsuites>`},
		"suite name is the path":  {"e2e/a.js", `<testsuites><testsuite name="e2e/a.js"><testcase name="t"/></testsuite></testsuites>`},
		"class name is the path":  {"e2e/a.js", `<testsuite><testcase classname="e2e/a.js" name="t"/></testsuite>`},
		"dotted class":            {"tests/test_a.py", `<testsuites><testsuite name="pytest"><testcase classname="tests.test_a" name="t"/></testsuite></testsuites>`},
		"nested suites":           {"e2e/a.js", `<testsuites><testsuite name="o" file="e2e/a.js"><testsuite name="i"><testcase name="t"/></testsuite></testsuite></testsuites>`},
		"no class, a dotted name": {"tests/test_a.py", `<testsuite><testcase classname="" name="tests.test_a"/></testsuite>`},
	} {
		got, err := collect(t, []string{c.spec}, c.doc)
		if err != nil || len(got.Problems) > 0 || len(got.Specs) != 1 || got.Specs[0].Path != c.spec || got.Specs[0].MS != nil {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
	}
}

func TestADottedClassTakesTheLongestSpec(t *testing.T) {
	got, err := collect(t, []string{"a.py", "a/b.py", "a/b/c.py"}, `<testsuite>
		<testcase classname="a.b.c.TestX" name="t1"/><testcase classname="a.b.TestX" name="t2"/><testcase classname="a.TestX" name="t3"/></testsuite>`)
	want := []string{"a.py › TestX › t3=pass", "a/b.py › TestX › t2=pass", "a/b/c.py › TestX › t1=pass"}
	if err != nil || len(got.Problems) > 0 || !slices.Equal(names(got), want) {
		t.Errorf("got %v %v %v", names(got), got.Problems, err)
	}
}

func TestACaseWithNoSingleSpecIsAProblemNeverAGuess(t *testing.T) {
	for want, c := range map[string]struct {
		planned []string
		doc     string
	}{
		"names no listed spec":                {[]string{".py", "a.py"}, `<testsuite><testcase classname="b.TestX" name="t"/><testcase classname="a" name="t"/></testsuite>`},
		"names tests/a.js and tests/a.ts":     {[]string{"tests/a.js", "tests/a.ts"}, `<testsuite><testcase classname="tests.a" name="t"/></testsuite>`},
		"names base.py and derived.py":        {[]string{"base.py", "derived.py"}, `<testsuite><testcase classname="derived.TestX" file="base.py" name="t"/></testsuite>`},
		"no result of tests/b.py":             {[]string{"tests/a.py", "tests/b.py"}, `<testsuite><testcase classname="tests.a" name="t"/></testsuite>`},
		"reports an error outside a test: no": {[]string{"a.py"}, `<testsuite><testcase classname="a" name="t"/><error message="no"/></testsuite>`},
	} {
		got, err := collect(t, c.planned, c.doc)
		if err != nil || !got.Failed() || !strings.Contains(strings.Join(got.Problems, "\n"), want) || !strings.Contains(strings.Join(got.Problems, "\n"), "(fix: ") {
			t.Errorf("want a problem with a fix that says %q, got %v, %v", want, got.Problems, err)
		}
	}
	got, err := collect(t, []string{"tests/a.js", "tests/a.ts"}, `<testsuite><testcase classname="tests.a" file="tests/a.ts" name="t"/><testcase classname="tests.a" file="tests/a.js" name="t"/></testsuite>`)
	if err != nil || len(got.Problems) > 0 || len(got.Specs) != 2 {
		t.Errorf("the file attribute settles two specs of one dotted name, got %+v, %v", got, err)
	}
}

func TestAClassOfAFileNobodyListedIsNotTakenForAShorterSpec(t *testing.T) {
	for doc, want := range map[string]string{
		`<testcase classname="a.b.TestX" name="t"/>`:             "ran a/b.py, which it was not given (fix: ",
		`<testcase classname="a.b.TestX" name="t" file="a.py"/>`: "names a.py and a/b.py, so vtc cannot tell which spec ran it (fix: ",
	} {
		dir, results := t.TempDir(), t.TempDir()
		write(t, dir, map[string]string{"a.py": "", "a/b.py": ""})
		write(t, results, map[string]string{"r.xml": `<testsuite><testcase classname="a.TestX.TestNested" name="t"/>` + doc + `</testsuite>`})
		got, err := parse(t, spec.Name, generic(nil)).Collect(dir, results, dir, []string{"a.py"}, []string{"a.py"})
		if err != nil || len(got.Problems) != 1 || !strings.Contains(got.Problems[0], want) || !slices.Contains(names(got), "a.py › TestX.TestNested › t=pass") {
			t.Errorf("want one problem that says %q, got %q %q, %v", want, got.Problems, names(got), err)
		}
	}
}

func TestACaseBelongsToTheNameOfItsClassOrSuite(t *testing.T) {
	for _, c := range []struct {
		listed []string
		doc    string
		want   []string
	}{
		{[]string{"shop.CartTest", "shop.CartTestExtra"}, `<testsuite name="Gradle suite"><testcase classname="shop.CartTest" name="adds"/><testcase classname="shop.CartTestExtra" name="adds"/></testsuite>`,
			[]string{"shop.CartTest › adds=pass", "shop.CartTestExtra › adds=pass"}},
		{[]string{"shop.CartTest"}, `<testsuite name="shop.CartTest$Inner"><testcase classname="shop.CartTest$Inner" name="adds"/></testsuite>`, []string{"shop.CartTest › Inner › adds=pass"}},
		{[]string{"shop.CartTest", "shop.CartTest$Inner"}, `<testsuite><testcase classname="shop.CartTest$Inner$Deep" name="adds"/><testcase classname="shop.CartTest" name="adds"/></testsuite>`,
			[]string{"shop.CartTest › adds=pass", "shop.CartTest$Inner › Deep › adds=pass"}},
		{[]string{"shop", "shop::cart"}, `<testsuites><testsuite name="shop"><testcase classname="shop" name="tests::adds"/></testsuite><testsuite name="shop::cart"><testcase classname="shop::cart" name="adds"/></testsuite></testsuites>`,
			[]string{"shop › tests::adds=pass", "shop::cart › adds=pass"}},
		{[]string{"shop/cart"}, `<testsuite name="x"><testcase classname="shop.cart.CartTest" name="adds"/></testsuite>`, []string{"shop/cart › CartTest › adds=pass"}},
		{[]string{"cart"}, `<testsuites><testsuite name="cart"><testsuite name="deep"><testcase classname="Total" name="adds"/></testsuite></testsuite></testsuites>`, []string{"cart › Total › adds=pass"}},
	} {
		got, err := collectOf(t, named(t, nil), c.listed, c.listed, c.doc)
		if err != nil || len(got.Problems) > 0 || !slices.Equal(names(got), c.want) {
			t.Errorf("%v: got %q %v %v", c.listed, names(got), got.Problems, err)
		}
	}
}

func TestAProblemOfManyTestsIsToldOnce(t *testing.T) {
	other := `<testcase classname="Other" name="t"/>`
	got, err := collectOf(t, named(t, nil), []string{"CartTest"}, []string{"CartTest"}, `<testsuite><testcase classname="CartTest" name="t"/>`+strings.Repeat(other, 500)+`</testsuite>`)
	if err != nil || len(got.Problems) != 1 || !strings.Contains(got.Problems[0], `the test "t" and 499 like it (file "", classname "Other", suite "") names no listed spec`) {
		t.Errorf("got %q, %v", got.Problems, err)
	}
}

func TestASpecThatRanTwiceInOneShardIsAProblem(t *testing.T) {
	doc := func(cases string) string {
		return `<testsuites><testsuite name="run">` + cases + `</testsuite></testsuites>`
	}
	one, two := `<testcase classname="a" name="t"/>`, `<testcase classname="b" name="t"/>`
	for _, c := range []struct {
		docs []string
		want string
	}{
		{[]string{doc(one + two), doc(two)}, "b.py (deep/a.xml, deep/b.xml) ran more than once in this shard (fix: "},
		{[]string{doc(one + two), doc(one + two)}, "a.py (deep/a.xml, deep/b.xml) and 1 like it ran more than once in this shard (fix: "},
		{[]string{doc(two), `<testsuites><testsuite name="a.py">` + one + `</testsuite><testsuite name="a.py">` + one + `</testsuite></testsuites>`}, "a.py (deep/b.xml) ran more than once in this shard (fix: "},
		{[]string{doc(one + one), doc(two)}, ""},
		{[]string{doc(one + two), doc(`<testcase classname="a" name="t2"/>`)}, ""},
		{[]string{doc(one + two), doc(`<testcase classname="a.Other" name="t"/>`)}, ""},
		{[]string{doc(one + two), `<testsuite name="when empty">` + one + `</testsuite>`}, ""},
		{[]string{doc(two), `<testsuites><testsuite name="a.py"><testsuite name="empty">` + one + `</testsuite><testsuite name="empty">` + one + `</testsuite></testsuite></testsuites>`}, ""},
	} {
		got, err := collect(t, []string{"a.py", "b.py"}, c.docs...)
		if all := strings.Join(got.Problems, "\n"); err != nil || got.Failed() != (c.want != "") || !strings.HasPrefix(all, c.want) || len(got.Problems) > 1 {
			t.Errorf("%q: want the problem %q, got %q, %v", c.docs, c.want, got.Problems, err)
		}
	}
}

func TestATestOfAnotherShardIsAProblem(t *testing.T) {
	for want, c := range map[string]struct {
		o      spec.Options
		listed []string
		doc    string
	}{
		"ran CartTestExtra, which it was not given":  {named(t, nil), []string{"CartTest", "CartTestExtra"}, `<testsuite><testcase classname="CartTest" name="t"/><testcase classname="CartTestExtra" name="t"/></testsuite>`},
		"ran CartTest$Inner, which it was not given": {named(t, nil), []string{"CartTest", "CartTest$Inner"}, `<testsuite><testcase classname="CartTest" name="t"/><testcase classname="CartTest$Inner" name="t"/></testsuite>`},
		"names AllTests and CartTest":                {named(t, nil), []string{"AllTests", "CartTest"}, `<testsuite name="AllTests"><testcase classname="CartTest" name="t"/></testsuite>`},
		`(file "", classname "Other", suite "All")`:  {named(t, nil), []string{"CartTest"}, `<testsuite name="All"><testcase classname="CartTest" name="t"/><testcase classname="Other" name="t"/></testsuite>`},
		"names base.py and derived.py":               {parse(t, spec.Name, generic(nil)), []string{"base.py", "derived.py"}, `<testsuite><testcase classname="derived.TestX" file="base.py" name="t"/></testsuite>`},
		"ran a/b.py, which it was not given":         {parse(t, spec.Name, generic(nil)), []string{"a.py", "a/b.py"}, `<testsuite><testcase classname="a.TestX" name="t"/><testcase classname="a.b.TestX" name="t"/></testsuite>`},
	} {
		got, err := collectOf(t, c.o, c.listed, c.listed[:1], c.doc)
		if all := strings.Join(got.Problems, "\n"); err != nil || !got.Failed() || !strings.Contains(all, want) || !strings.Contains(all, "(fix: ") {
			t.Errorf("want a problem with a fix that says %q, got %v, %v", want, got.Problems, err)
		}
	}
}

func TestFilesThatAreNoJUnitProveNothing(t *testing.T) {
	if got, err := collect(t, []string{"a.py"}); err != nil || len(got.Problems) != 1 || !strings.HasPrefix(got.Problems[0], "the command wrote no JUnit file (fix: ") || !got.Failed() {
		t.Errorf("got %+v, %v", got, err)
	}
	for doc, want := range map[string]string{
		"":                           "the file is empty",
		"<html></html>":              "its root is <html>",
		"<testsuite><testcase name=": "which is no JUnit file",
		`<testsuite><testcase classname="a" name="t" time="0,5"/></testsuite>`: `the time "0,5"`,
	} {
		got, err := collect(t, []string{"a.py", "b.py"}, doc, `<testsuite><testcase classname="b" name="t"/></testsuite>`)
		all := strings.Join(got.Problems, "\n")
		if err != nil || !strings.Contains(all, want) || !strings.Contains(all, "(fix: ") || !strings.Contains(all, "no result of a.py") || !slices.Equal(names(got), []string{"b.py › t=pass"}) {
			t.Errorf("want a problem that says %q beside the result of b.py, got %q %q, %v", want, all, names(got), err)
		}
	}
}

func TestAReportWithAnotherEndingIsNamed(t *testing.T) {
	dir, results := t.TempDir(), t.TempDir()
	write(t, results, map[string]string{"wdio-0-0-junit-reporter.log": "<testsuites/>"})
	got, err := parse(t, spec.Name, generic(nil)).Collect(dir, results, dir, []string{"a.py"}, []string{"a.py"})
	if err != nil || len(got.Problems) != 1 || !strings.HasPrefix(got.Problems[0], "the command wrote no JUnit file, only wdio-0-0-junit-reporter.log (fix: ") {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestManySpecsOfOneProblemAreToldOnce(t *testing.T) {
	planned := []string{"a.py"}
	for i := range 40 {
		planned = append(planned, fmt.Sprintf("s%02d.py", i))
	}
	got, err := collect(t, planned, `<testsuite><testcase classname="a" name="t"/></testsuite>`)
	if err != nil || len(got.Problems) != 1 || !strings.HasPrefix(got.Problems[0], "no result of s00.py, s01.py, ") || !strings.Contains(got.Problems[0], ", s09.py and 30 more (fix: ") {
		t.Errorf("got %q, %v", got.Problems, err)
	}
}

func TestOutcomesTimesAndNamesComeFromTheCases(t *testing.T) {
	want := []string{"a.py › ok=pass", "a.py › ok #2=pass", "a.py › bad=fail", "a.py › err=fail", "a.py › later=skip", "a.py › shaky=pass", "a.py › off=skip", "a.py › gone=skip", "a.py › told=skip"}
	got, err := collect(t, []string{"a.py"}, `<testsuite>
		<testcase classname="a" name="ok" time="1,234.5"/><testcase classname="a" name="ok" time="0.25"/>
		<testcase classname="a" name="bad" time="0"><failure message="short">long</failure></testcase>
		<testcase classname="a" name="err"><error message="broke"/></testcase>
		<testcase classname="a" name="later"><skipped message="why"/></testcase>
		<testcase classname="a" name="shaky" time="1"><flakyFailure message="once"/><flakyError message="twice"/></testcase>
		<testcase classname="a" name="off" status="notrun" result="suppressed"/><testcase classname="a" name="gone" status="disabled"/>
		<testcase classname="a" name="told"><skipped type="skip"> needs a printer
		</skipped></testcase></testsuite>`)
	if err != nil || !slices.Equal(names(got), want) || !got.Failed() {
		t.Fatalf("got %v, %v", names(got), err)
	}
	one := got.Specs[0]
	if *one.MS != 1235750 || one.Tests[2].Message != "short\nlong" || one.Tests[3].Message != "broke" || one.Tests[3].MS != nil || !one.Tests[5].Flaky() || len(one.Tests[5].Attempts) != 3 {
		t.Errorf("got %+v", one)
	}
	if one.Tests[4].Message != "why" || one.Tests[8].Message != "needs a printer" {
		t.Errorf("the reasons to skip are %q and %q", one.Tests[4].Message, one.Tests[8].Message)
	}
	if units := got.TimingRun(time.Now()).Units; len(units) != 0 {
		t.Errorf("a failed spec must record no time, got %v", units)
	}
}

func TestLongMessagesAreCut(t *testing.T) {
	got, err := collect(t, []string{"a.py"}, `<testsuite><testcase classname="a" name="t"><failure>`+strings.Repeat("é", 10000)+`</failure></testcase></testsuite>`)
	if err != nil {
		t.Fatal(err)
	}
	if m := got.Specs[0].Tests[0].Message; len(m) > 9000 || !strings.HasSuffix(m, "bytes cut]") || strings.Contains(m, "\uFFFD") {
		t.Errorf("a message of 20000 bytes must be cut between characters, got %d bytes", len(m))
	}
}

func TestTheMergedJUnitReadsBackTheSame(t *testing.T) {
	ms := int64(1500)
	specs := []spec.SpecResult{
		{Path: "b.py", MS: &ms, Tests: []spec.TestResult{{Name: `quote " < & >`, Result: spec.Pass, MS: &ms, Attempts: []string{"failed", "passed"}, Message: "once"}}},
		{Path: "a.py", Error: "SyntaxError\nline 2", Tests: []spec.TestResult{{Name: "bad", Result: spec.Fail, Message: "x"}, {Name: "later", Result: spec.Skip}}},
	}
	doc, err := spec.JUnit("api", spec.UnitFile, specs)
	if err != nil {
		t.Fatal(err)
	}
	if classes, err := spec.JUnit("api", spec.UnitName, specs); err != nil || strings.Contains(string(classes), " file=") || !strings.Contains(string(doc), ` file="a.py"`) {
		t.Errorf("only a spec that is a file has a file attribute: %v\n%s", err, classes)
	}
	var root struct {
		Tests    int `xml:"tests,attr"`
		Failures int `xml:"failures,attr"`
		Errors   int `xml:"errors,attr"`
		Skipped  int `xml:"skipped,attr"`
	}
	if err := xml.Unmarshal(doc, &root); err != nil || root.Tests != 4 || root.Failures != 1 || root.Errors != 1 || root.Skipped != 1 {
		t.Errorf("got %+v, %v\n%s", root, err, doc)
	}
	got, err := collect(t, []string{"a.py", "b.py"}, string(doc))
	if err != nil || len(got.Problems) > 0 || !slices.Equal(names(got), []string{"a.py › a.py=fail", "a.py › bad=fail", "a.py › later=skip", `b.py › quote " < & >=pass`}) {
		t.Errorf("got %v %v %v", names(got), got.Problems, err)
	}
	if !got.Specs[1].Tests[0].Flaky() {
		t.Error("a flaky test must stay flaky in the merged file")
	}
}
