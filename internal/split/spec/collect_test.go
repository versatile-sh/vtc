package spec_test

import (
	"encoding/xml"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

func collect(t *testing.T, planned []string, docs ...string) (spec.Results, error) {
	t.Helper()
	dir, results := t.TempDir(), t.TempDir()
	for i, d := range docs {
		write(t, results, map[string]string{filepath.Join("deep", string(rune('a'+i))+".xml"): strings.ReplaceAll(d, "ROOT", filepath.ToSlash(dir))})
	}
	return parse(t, spec.Name, generic(nil)).Collect(dir, results, dir, planned)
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
		"file URL in a property":  {"e2e/a.js", `<testsuites><testsuite name="x"><properties><property name="file" value="file://ROOT/e2e/a.js"/></properties><testcase name="t"/></testsuite></testsuites>`},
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
		"names no spec of this shard":         {[]string{"a.py"}, `<testsuite><testcase classname="b.TestX" name="t"/><testcase classname="a" name="t"/></testsuite>`},
		"names tests/a.js and tests/a.ts":     {[]string{"tests/a.js", "tests/a.ts"}, `<testsuite><testcase classname="tests.a" name="t"/></testsuite>`},
		"names base.py and derived.py":        {[]string{"base.py", "derived.py"}, `<testsuite><testcase classname="derived.TestX" file="base.py" name="t"/></testsuite>`},
		"tests/b.py has no result":            {[]string{"tests/a.py", "tests/b.py"}, `<testsuite><testcase classname="tests.a" name="t"/></testsuite>`},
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

func TestFilesThatAreNoJUnitAreRefused(t *testing.T) {
	_, err := collect(t, []string{"a.py"})
	refused(t, err, "wrote no JUnit file")
	for doc, want := range map[string]string{
		"":                           "the file is empty",
		"<html></html>":              "its root is <html>",
		"<testsuite><testcase name=": "which is no JUnit file",
		`<testsuite><testcase classname="a" name="t" time="0,5"/></testsuite>`: `the time "0,5"`,
	} {
		_, err := collect(t, []string{"a.py"}, doc)
		refused(t, err, want)
	}
}

func TestOutcomesTimesAndNamesComeFromTheCases(t *testing.T) {
	want := []string{"a.py › ok=pass", "a.py › ok #2=pass", "a.py › bad=fail", "a.py › err=fail", "a.py › later=skip", "a.py › shaky=pass"}
	got, err := collect(t, []string{"a.py"}, `<testsuite>
		<testcase classname="a" name="ok" time="1,234.5"/><testcase classname="a" name="ok" time="0.25"/>
		<testcase classname="a" name="bad" time="0"><failure message="short">long</failure></testcase>
		<testcase classname="a" name="err"><error message="broke"/></testcase>
		<testcase classname="a" name="later"><skipped message="why"/></testcase>
		<testcase classname="a" name="shaky" time="1"><flakyFailure message="once"/><flakyError message="twice"/></testcase></testsuite>`)
	if err != nil || !slices.Equal(names(got), want) || !got.Failed() {
		t.Fatalf("got %v, %v", names(got), err)
	}
	one := got.Specs[0]
	if *one.MS != 1235750 || one.Tests[2].Message != "long" || one.Tests[3].Message != "broke" || one.Tests[3].MS != nil || !one.Tests[5].Flaky() || len(one.Tests[5].Attempts) != 3 {
		t.Errorf("got %+v", one)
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
	doc, err := spec.JUnit("api", specs)
	if err != nil {
		t.Fatal(err)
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
