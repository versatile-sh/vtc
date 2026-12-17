package junit_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/report/junit"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestGolden(t *testing.T) {
	cases := []struct {
		name    string
		streams []spec
	}{
		{name: "pass", streams: []spec{{file: "pass.json"}}},
		{name: "fail", streams: []spec{{file: "fail.json"}}},
		{name: "panic", streams: []spec{{file: "panic.json"}}},
		{name: "build", streams: []spec{{file: "build.json"}}},
		{name: "count", streams: []spec{{file: "count.json"}}},
		{name: "cached", streams: []spec{{file: "cached.json"}}},
		{name: "shards", streams: []spec{{file: "shard-a.json", name: "01"}, {file: "shard-b.json", name: "02"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotXML, err := junit.JUnit(open(t, tc.streams...)...)
			if err != nil {
				t.Fatal(err)
			}
			requireValid(t, gotXML)
			golden(t, tc.name+".xml", gotXML)
			gotMD := junit.Summary(open(t, tc.streams...)...)
			if strings.HasPrefix(gotMD, "junit:") {
				t.Fatalf("summary: %s", gotMD)
			}
			golden(t, tc.name+".md", []byte(gotMD))
		})
	}
}

func TestPartitionMatchesUnsplit(t *testing.T) {
	for _, file := range []string{"pass.json", "fail.json", "panic.json", "build.json", "count.json", "shard.json", "cached.json"} {
		t.Run(file, func(t *testing.T) {
			raw := read(t, file)
			left, right := splitEvents(raw)
			whole, err := junit.JUnit(junit.Stream{Reader: bytes.NewReader(raw)})
			if err != nil {
				t.Fatal(err)
			}
			merged, err := junit.JUnit(
				junit.Stream{Name: "b", Reader: bytes.NewReader(right)},
				junit.Stream{Name: "a", Reader: bytes.NewReader(left)},
			)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(whole, merged) {
				t.Fatalf("merged shards differ from the unsplit stream\nunsplit:\n%s\nmerged:\n%s", whole, merged)
			}
			swapped, err := junit.JUnit(
				junit.Stream{Name: "a", Reader: bytes.NewReader(left)},
				junit.Stream{Name: "b", Reader: bytes.NewReader(right)},
			)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(whole, swapped) {
				t.Fatalf("swapped shards differ\n%s", swapped)
			}
			sumA := junit.Summary(junit.Stream{Reader: bytes.NewReader(raw)})
			sumB := junit.Summary(
				junit.Stream{Reader: bytes.NewReader(right)},
				junit.Stream{Reader: bytes.NewReader(left)},
			)
			if sumA != sumB {
				t.Fatalf("summary changed\nunsplit:\n%s\nmerged:\n%s", sumA, sumB)
			}
		})
	}
}

func TestRealShardsCoverTheUnsplitTests(t *testing.T) {
	whole := casesOf(t, spec{file: "shard.json"})
	parts := casesOf(t, spec{file: "shard-a.json", name: "01"}, spec{file: "shard-b.json", name: "02"})
	if !reflect.DeepEqual(names(whole), names(parts)) {
		t.Fatalf("shard cases %v, unsplit %v", names(parts), names(whole))
	}
	md := junit.Summary(open(t, spec{file: "shard-a.json", name: "01"}, spec{file: "shard-b.json", name: "02"})...)
	if !strings.Contains(md, "| 01 |") || !strings.Contains(md, "| 02 |") {
		t.Fatalf("shard table:\n%s", md)
	}
	swapped := junit.Summary(open(t, spec{file: "shard-b.json", name: "02"}, spec{file: "shard-a.json", name: "01"})...)
	if md != swapped {
		t.Fatalf("shard summary depends on stream order\n%s\n%s", md, swapped)
	}
}

func TestParallelSubtestsStaySeparate(t *testing.T) {
	doc := decode(t, mustJUnit(t, spec{file: "fail.json"}))
	byName := map[string]xCase{}
	for _, c := range doc.Suites[0].Cases {
		byName[c.Name] = c
	}
	for _, name := range []string{"TestFail", "TestPar", "TestPar/a", "TestPar/b"} {
		if _, ok := byName[name]; !ok {
			t.Fatalf("missing %s in %#v", name, doc.Suites[0].Cases)
		}
	}
	if byName["TestPar/a"].Failure != nil || byName["TestPar/a"].Skipped != nil {
		t.Fatalf("TestPar/a = %#v", byName["TestPar/a"])
	}
	if !strings.Contains(byName["TestPar/b"].Failure.Body, "subtest broke") || strings.Contains(byName["TestPar/b"].Failure.Body, "values differ") {
		t.Fatalf("TestPar/b body:\n%s", byName["TestPar/b"].Failure.Body)
	}
	if !strings.Contains(byName["TestFail"].Failure.Body, "values differ") || strings.Contains(byName["TestFail"].Failure.Body, "subtest broke") {
		t.Fatalf("TestFail body:\n%s", byName["TestFail"].Failure.Body)
	}
	if byName["TestFail"].Failure.Message != "fail_test.go:6: values differ" {
		t.Fatalf("message %q", byName["TestFail"].Failure.Message)
	}
}

func TestPanicFailsTheRunningTest(t *testing.T) {
	doc := decode(t, mustJUnit(t, spec{file: "panic.json"}))
	if len(doc.Suites) != 1 || len(doc.Suites[0].Cases) != 1 {
		t.Fatalf("suites %#v", doc.Suites)
	}
	c := doc.Suites[0].Cases[0]
	if c.Name != "TestCrash" || c.Failure == nil || c.Failure.Message != "panic: boom" || !strings.Contains(c.Failure.Body, "panic: boom") {
		t.Fatalf("case %#v", c)
	}
	if doc.Failures != 1 || doc.Suites[0].Failures != 1 {
		t.Fatalf("totals %+v suite %+v", doc, doc.Suites[0])
	}
}

func TestOutputAfterTheLastEvent(t *testing.T) {
	raw := append(append([]byte{}, read(t, "panic.json")...), []byte("\nleftover from the binary\n")...)
	doc := decode(t, mustXML(t, raw))
	body := doc.Suites[0].Cases[0].Failure.Body
	if !strings.Contains(body, "panic: boom") || !strings.Contains(body, "leftover from the binary") {
		t.Fatalf("body:\n%s", body)
	}
	cut := cutPackageResult(t, read(t, "panic.json"))
	cut = append(cut, []byte("killed mid-test\n")...)
	doc = decode(t, mustXML(t, cut))
	body = doc.Suites[0].Cases[0].Failure.Body
	if doc.Suites[0].Cases[0].Name != "TestCrash" || !strings.Contains(body, "killed mid-test") {
		t.Fatalf("truncated case %#v", doc.Suites[0].Cases[0])
	}
}

func TestBuildFailure(t *testing.T) {
	doc := decode(t, mustJUnit(t, spec{file: "build.json"}))
	if len(doc.Suites) != 1 || len(doc.Suites[0].Cases) != 1 {
		t.Fatalf("suites %#v", doc)
	}
	c := doc.Suites[0].Cases[0]
	if c.Name != "example.com/build" || c.Classname != "example.com/build" || c.Failure == nil || c.Failure.Type != "build" {
		t.Fatalf("case %#v", c)
	}
	if !strings.Contains(c.Failure.Message, "bad.go:") || !strings.Contains(c.Failure.Body, "[build failed]") {
		t.Fatalf("failure %#v", c.Failure)
	}
	if doc.Tests != 1 || doc.Failures != 1 || doc.Errors != 0 {
		t.Fatalf("totals %+v", doc)
	}
}

func TestCountRepeatsEveryRun(t *testing.T) {
	doc := decode(t, mustJUnit(t, spec{file: "count.json"}))
	var add, skip int
	for _, c := range doc.Suites[0].Cases {
		switch c.Name {
		case "TestAdd":
			add++
			if c.Failure != nil || c.Skipped != nil {
				t.Fatalf("TestAdd %#v", c)
			}
		case "TestSkip":
			skip++
			if c.Skipped == nil {
				t.Fatalf("TestSkip %#v", c)
			}
		default:
			t.Fatalf("unexpected %s", c.Name)
		}
	}
	if add != 2 || skip != 2 || doc.Tests != 4 || doc.Skipped != 2 {
		t.Fatalf("add %d skip %d totals %+v", add, skip, doc)
	}
}

func TestCachedPackageIsNotAFailure(t *testing.T) {
	doc := decode(t, mustJUnit(t, spec{file: "cached.json"}))
	if doc.Failures != 0 || doc.Tests != 2 || doc.Skipped != 1 {
		t.Fatalf("full cached replay %+v", doc)
	}
	short := cachedNotice(t, read(t, "cached.json"))
	doc = decode(t, mustXML(t, short))
	if doc.Failures != 0 || doc.Tests != 0 || len(doc.Suites) != 1 || len(doc.Suites[0].Cases) != 0 {
		t.Fatalf("cached notice %+v", doc)
	}
	md := junit.Summary(junit.Stream{Reader: bytes.NewReader(short)})
	if !strings.Contains(md, "0 failed") || strings.Contains(md, "example.com/pass | example.com/pass") {
		t.Fatalf("summary:\n%s", md)
	}
}

func TestSlowestPackagesStopAtTen(t *testing.T) {
	var streams []junit.Stream
	for i := 1; i <= 12; i++ {
		raw := fmt.Sprintf("{\"Action\":\"pass\",\"Package\":\"example.com/p%02d\",\"Elapsed\":%d}\n", i, i)
		streams = append(streams, junit.Stream{Reader: strings.NewReader(raw)})
	}
	md := junit.Summary(streams...)
	if strings.Contains(md, "example.com/p01") || strings.Contains(md, "example.com/p02") {
		t.Fatalf("fast package listed:\n%s", md)
	}
	slow := md[strings.Index(md, "### Slowest packages"):]
	p12 := strings.Index(slow, "example.com/p12")
	p03 := strings.Index(slow, "example.com/p03")
	if p12 < 0 || p03 < 0 || p12 > p03 {
		t.Fatalf("order:\n%s", slow)
	}
	if strings.Count(slow, "example.com/p") != 10 {
		t.Fatalf("want 10 packages\n%s", slow)
	}
}

func TestRejectsAPlainLog(t *testing.T) {
	raw := []byte("ok  \texample.com/pass\t0.1s\n")
	if _, err := junit.JUnit(junit.Stream{Reader: bytes.NewReader(raw)}); err == nil {
		t.Fatal("plain log accepted")
	}
	if _, err := junit.JUnit(junit.Stream{Name: "01"}); err == nil {
		t.Fatal("nil reader accepted")
	}
	md := junit.Summary(junit.Stream{Reader: bytes.NewReader(raw)})
	if !strings.HasPrefix(md, "junit:") {
		t.Fatalf("summary %q", md)
	}
}

func TestJUnitWithGapsAddsAnErrorPerMissingShardAndUnit(t *testing.T) {
	raw := []byte("{\"Action\":\"pass\",\"Package\":\"example.com/p\",\"Test\":\"TestA\",\"Elapsed\":0.1}\n{\"Action\":\"pass\",\"Package\":\"example.com/p\",\"Elapsed\":0.1}\n")
	plain, err := junit.JUnit(junit.Stream{Name: "shard 0", Reader: bytes.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	same, err := junit.JUnitWithGaps(nil, junit.Stream{Name: "shard 0", Reader: bytes.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, same) {
		t.Fatalf("empty gaps changed the report\n%s", same)
	}
	gaps := []junit.Gap{
		{Name: "shard 2", Message: "shard 2: no record"},
		{Name: "example.com/q", Message: "example.com/q ran in no shard"},
	}
	got, err := junit.JUnitWithGaps(gaps, junit.Stream{Name: "shard 0", Reader: bytes.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`errors="2"`,
		`<error message="shard 2: no record" type="error">`,
		`<error message="example.com/q ran in no shard" type="error">`,
		`name="TestA"`,
		`name="vtc"`,
	} {
		if !bytes.Contains(got, []byte(want)) {
			t.Fatalf("report missing %s\n%s", want, got)
		}
	}
	swapped, err := junit.JUnitWithGaps(
		[]junit.Gap{gaps[1], gaps[0]},
		junit.Stream{Name: "shard 0", Reader: bytes.NewReader(raw)},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, swapped) {
		t.Fatalf("gap order changed the report\n%s\n%s", got, swapped)
	}
	only, err := junit.JUnitWithGaps(gaps[:1])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(only, []byte(`tests="1"`)) || !bytes.Contains(only, []byte(`errors="1"`)) || bytes.Contains(only, []byte(`name="TestA"`)) {
		t.Fatalf("gaps alone:\n%s", only)
	}
}

func TestEmptyStream(t *testing.T) {
	got, err := junit.JUnit(junit.Stream{Reader: strings.NewReader("")})
	if err != nil {
		t.Fatal(err)
	}
	requireValid(t, got)
	if !bytes.Contains(got, []byte(`tests="0"`)) || !bytes.Contains(got, []byte(`failures="0"`)) {
		t.Fatalf("%s", got)
	}
	md := junit.Summary(junit.Stream{Reader: strings.NewReader("")})
	if md != "0 packages, 0 tests, 0 failed, 0 skipped in 0s\n\n### Failed tests\n\n| Package | Test | Failure |\n| --- | --- | --- |\n\n### Slowest packages\n\n| Package | Time |\n| --- | --- |\n" {
		t.Fatalf("summary:\n%s", md)
	}
}

type spec struct {
	file string
	name string
}

func open(t *testing.T, specs ...spec) []junit.Stream {
	t.Helper()
	out := make([]junit.Stream, 0, len(specs))
	for _, s := range specs {
		out = append(out, junit.Stream{Name: s.name, Reader: bytes.NewReader(read(t, s.file))})
	}
	return out
}

func read(t *testing.T, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "streams", file))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustJUnit(t *testing.T, specs ...spec) []byte {
	t.Helper()
	got, err := junit.JUnit(open(t, specs...)...)
	if err != nil {
		t.Fatal(err)
	}
	requireValid(t, got)
	return got
}

func mustXML(t *testing.T, raw []byte) []byte {
	t.Helper()
	got, err := junit.JUnit(junit.Stream{Reader: bytes.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	requireValid(t, got)
	return got
}

func casesOf(t *testing.T, specs ...spec) []xCase {
	t.Helper()
	doc := decode(t, mustJUnit(t, specs...))
	var out []xCase
	for _, s := range doc.Suites {
		out = append(out, s.Cases...)
	}
	return out
}

func names(cases []xCase) []string {
	out := make([]string, 0, len(cases))
	for _, c := range cases {
		status := "pass"
		switch {
		case c.Failure != nil:
			status = "fail"
		case c.Skipped != nil:
			status = "skip"
		}
		out = append(out, c.Classname+" "+c.Name+" "+status+" "+c.Time)
	}
	return out
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("%s differs\ngot:\n%s", path, got)
	}
}

func splitEvents(raw []byte) (left, right []byte) {
	var a, b bytes.Buffer
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev struct {
			Test string
		}
		if json.Unmarshal(bytes.TrimSpace(line), &ev) != nil || ev.Test == "" || !toRight(ev.Test) {
			a.Write(line)
			a.WriteByte('\n')
			continue
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return a.Bytes(), b.Bytes()
}

func toRight(test string) bool {
	top := test
	if i := strings.IndexByte(top, '/'); i >= 0 {
		top = top[:i]
	}
	switch top {
	case "TestSkip", "TestPar", "TestTwo", "TestCrash":
		return true
	default:
		return false
	}
}

func cutPackageResult(t *testing.T, raw []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	for _, line := range bytes.Split(raw, []byte("\n")) {
		trim := bytes.TrimSpace(line)
		if len(trim) == 0 {
			continue
		}
		var ev struct {
			Test   string
			Action string
		}
		if json.Unmarshal(trim, &ev) == nil && ev.Test == "" && (ev.Action == "fail" || ev.Action == "pass") {
			continue
		}
		b.Write(trim)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func cachedNotice(t *testing.T, raw []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	for _, line := range bytes.Split(raw, []byte("\n")) {
		trim := bytes.TrimSpace(line)
		if len(trim) == 0 {
			continue
		}
		if bytes.Contains(trim, []byte("(cached)")) {
			b.Write(trim)
			b.WriteByte('\n')
			continue
		}
		var ev struct {
			Test   string
			Action string
		}
		if json.Unmarshal(trim, &ev) == nil && ev.Test == "" && ev.Action == "pass" {
			b.Write(trim)
			b.WriteByte('\n')
		}
	}
	if !bytes.Contains(b.Bytes(), []byte("(cached)")) {
		t.Fatal("cached stream has no cached notice")
	}
	return b.Bytes()
}

type xSuites struct {
	XMLName  xml.Name `xml:"testsuites"`
	Tests    int      `xml:"tests,attr"`
	Failures int      `xml:"failures,attr"`
	Errors   int      `xml:"errors,attr"`
	Skipped  int      `xml:"skipped,attr"`
	Time     string   `xml:"time,attr"`
	Suites   []xSuite `xml:"testsuite"`
}

type xSuite struct {
	XMLName  xml.Name `xml:"testsuite"`
	Name     string   `xml:"name,attr"`
	Tests    int      `xml:"tests,attr"`
	Failures int      `xml:"failures,attr"`
	Errors   int      `xml:"errors,attr"`
	Skipped  int      `xml:"skipped,attr"`
	Time     string   `xml:"time,attr"`
	Cases    []xCase  `xml:"testcase"`
}

type xCase struct {
	XMLName   xml.Name  `xml:"testcase"`
	Classname string    `xml:"classname,attr"`
	Name      string    `xml:"name,attr"`
	Time      string    `xml:"time,attr"`
	Failure   *xFailure `xml:"failure"`
	Skipped   *xSkipped `xml:"skipped"`
}

type xFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

type xSkipped struct {
	Message string `xml:"message,attr"`
	Body    string `xml:",chardata"`
}

var decimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func requireValid(t *testing.T, data []byte) {
	t.Helper()
	doc := decode(t, data)
	again, err := xml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var round xSuites
	if err := xml.Unmarshal(again, &round); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(doc, round) {
		t.Fatalf("encoding/xml round trip\n%#v\n%#v", doc, round)
	}
	if doc.Errors != 0 || !decimal.MatchString(doc.Time) {
		t.Fatalf("root %+v", doc)
	}
	var tests, failures, skipped int
	for _, s := range doc.Suites {
		if s.Errors != 0 || s.Name == "" || !decimal.MatchString(s.Time) {
			t.Fatalf("suite %+v", s)
		}
		nt, nf, ns := 0, 0, 0
		for _, c := range s.Cases {
			if c.Classname != s.Name || c.Name == "" || !decimal.MatchString(c.Time) {
				t.Fatalf("case %+v", c)
			}
			if c.Failure != nil && c.Skipped != nil {
				t.Fatalf("case has failure and skipped: %+v", c)
			}
			nt++
			if c.Failure != nil {
				nf++
				if c.Failure.Message == "" || c.Failure.Type == "" {
					t.Fatalf("failure %+v", c.Failure)
				}
			}
			if c.Skipped != nil {
				ns++
			}
		}
		if s.Tests != nt || s.Failures != nf || s.Skipped != ns {
			t.Fatalf("suite totals %+v counted %d %d %d", s, nt, nf, ns)
		}
		tests += nt
		failures += nf
		skipped += ns
	}
	if doc.Tests != tests || doc.Failures != failures || doc.Skipped != skipped {
		t.Fatalf("root totals %+v counted %d %d %d", doc, tests, failures, skipped)
	}
}

func decode(t *testing.T, data []byte) xSuites {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	var doc xSuites
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, data)
	}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if cd, ok := tok.(xml.CharData); ok && len(bytes.TrimSpace(cd)) == 0 {
			continue
		}
		t.Fatalf("trailing %T", tok)
	}
	return doc
}

func TestFlakyOptionRendersFailedTestsAsPassingInBothReports(t *testing.T) {
	raw := []byte("{\"Action\":\"run\",\"Package\":\"example.com/p\",\"Test\":\"TestA\"}\n" +
		"{\"Action\":\"output\",\"Package\":\"example.com/p\",\"Test\":\"TestA\",\"Output\":\"boom\\n\"}\n" +
		"{\"Action\":\"fail\",\"Package\":\"example.com/p\",\"Test\":\"TestA\",\"Elapsed\":0.1}\n" +
		"{\"Action\":\"fail\",\"Package\":\"example.com/p\",\"Elapsed\":0.1}\n")
	stream := func() junit.Stream { return junit.Stream{Name: "shard 0", Reader: bytes.NewReader(raw)} }
	plainXML, err := junit.JUnitWith(junit.Options{}, stream())
	if err != nil || !bytes.Contains(plainXML, []byte(`failures="1"`)) || !bytes.Contains(plainXML, []byte("<failure ")) {
		t.Fatalf("without the option:\n%s\n%v", plainXML, err)
	}
	opts := junit.Options{Flaky: true}
	x, err := junit.JUnitWith(opts, stream())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`failures="0"`, `errors="0"`, `<flakyFailure message="boom" type="failure">`} {
		if !bytes.Contains(x, []byte(want)) {
			t.Fatalf("JUnit missing %s\n%s", want, x)
		}
	}
	if bytes.Contains(x, []byte("<failure ")) {
		t.Fatalf("JUnit still carries a failure\n%s", x)
	}
	md := junit.SummaryWith(opts, stream())
	for _, want := range []string{"0 failed", "1 flaky", "### Flaky tests", "| example.com/p | TestA | boom |"} {
		if !strings.Contains(md, want) {
			t.Fatalf("summary missing %q\n%s", want, md)
		}
	}
	if plain := junit.SummaryWith(junit.Options{}, stream()); !strings.Contains(plain, "1 failed") || strings.Contains(plain, "flaky") {
		t.Fatalf("summary without the option:\n%s", plain)
	}
}

func TestGapsShowInTheSummaryAsFailedAndNotAsAPackage(t *testing.T) {
	raw := []byte("{\"Action\":\"pass\",\"Package\":\"example.com/p\",\"Test\":\"TestA\",\"Elapsed\":0.1}\n{\"Action\":\"pass\",\"Package\":\"example.com/p\",\"Elapsed\":0.1}\n")
	opts := junit.Options{Gaps: []junit.Gap{{Name: "example.com/p.TestB", Message: "planned test did not run in shard 0"}}}
	md := junit.SummaryWith(opts, junit.Stream{Name: "shard 0", Reader: bytes.NewReader(raw)})
	for _, want := range []string{"1 package, 2 tests, 1 failed", "| vtc | example.com/p.TestB | planned test did not run in shard 0 |"} {
		if !strings.Contains(md, want) {
			t.Fatalf("summary missing %q\n%s", want, md)
		}
	}
	x, err := junit.JUnitWith(opts, junit.Stream{Name: "shard 0", Reader: bytes.NewReader(raw)})
	if err != nil || !bytes.Contains(x, []byte(`errors="1"`)) {
		t.Fatalf("JUnit:\n%s\n%v", x, err)
	}
}

func loudStream(lines int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"Time":"2026-12-17T01:00:00.5Z","Action":"run","Package":"m/a","Test":"TestLoud"}` + "\n")
	for i := range lines {
		fmt.Fprintf(&b, "{\"Time\":\"2026-12-17T01:00:01.%06dZ\",\"Action\":\"output\",\"Package\":\"m/a\",\"Test\":\"TestLoud\",\"Output\":\"    a_test.go:9: reconciled \\\"%d\\\"\\n\"}\n", i, i)
	}
	b.WriteString(`{"Time":"2026-12-17T01:00:03Z","Action":"pass","Package":"m/a","Test":"TestLoud","Elapsed":2.5}` + "\n")
	b.WriteString(`{"Time":"2026-12-17T01:00:03.5Z","Action":"pass","Package":"m/a","Elapsed":3}` + "\n")
	return b.Bytes()
}

func TestBothReportsOfOneReadingAreTheOnesMadeApart(t *testing.T) {
	for _, file := range []string{"pass.json", "fail.json", "panic.json", "build.json", "count.json", "shard.json", "cached.json"} {
		raw := read(t, file)
		gaps := []junit.Gap{{Name: "shard 3", Message: "shard 3: no record"}}
		stream := func() junit.Stream { return junit.Stream{Name: "shard 1", Reader: bytes.NewReader(raw)} }
		report, err := junit.Read(junit.Options{}, stream())
		if err != nil {
			t.Fatal(err)
		}
		xml, err := junit.JUnitWithGaps(gaps, stream())
		if err != nil {
			t.Fatal(err)
		}
		if got := report.WithGaps(gaps).XML(); !bytes.Equal(got, xml) {
			t.Fatalf("%s: the XML of one reading differs:\n%s\nwant\n%s", file, got, xml)
		}
		if got := report.Markdown(); got != junit.Summary(stream()) {
			t.Fatalf("%s: the summary of one reading differs, or holds the gaps of the XML:\n%s", file, got)
		}
	}
}

func TestReadingALoudStreamAllocatesAboutOncePerLine(t *testing.T) {
	const lines = 5000
	raw := loudStream(lines)
	allocs := testing.AllocsPerRun(3, func() {
		if _, err := junit.Read(junit.Options{}, junit.Stream{Reader: bytes.NewReader(raw)}); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 2*lines {
		t.Fatalf("%.1f allocations per line, want at most 2: every line of a report costs its CI job that time", allocs/lines)
	}
}
