package spec

import (
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type junitSuite struct {
	Name   string          `xml:"name,attr"`
	File   string          `xml:"file,attr"`
	Props  []junitProperty `xml:"properties>property"`
	Suites []junitSuite    `xml:"testsuite"`
	Cases  []junitCase     `xml:"testcase"`
	Errors []junitNote     `xml:"error"`
}

type junitProperty struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type junitCase struct {
	Name          string      `xml:"name,attr"`
	Class         string      `xml:"classname,attr"`
	File          string      `xml:"file,attr"`
	Time          *string     `xml:"time,attr"`
	Status        string      `xml:"status,attr"`
	Failures      []junitNote `xml:"failure"`
	Errors        []junitNote `xml:"error"`
	Skipped       []junitNote `xml:"skipped"`
	FlakyFailures []junitNote `xml:"flakyFailure"`
	FlakyErrors   []junitNote `xml:"flakyError"`
}

type junitNote struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

func (n junitNote) text() string {
	body := plain(n.Text)
	if strings.Contains(firstLine(body), firstLine(plain(n.Message))) {
		return body
	}
	return plain(n.Message + "\n" + n.Text)
}

// Index is every listed spec of a step, ready to find the ones that a test names.
type Index struct {
	listed map[string]bool
	dotted map[string][]string
}

// Index makes the Index of the listed specs, once for all the commands of a shard.
func (o Options) Index(listed []string) Index {
	in := Index{listed: make(map[string]bool, len(listed)), dotted: make(map[string][]string, len(listed))}
	for _, p := range listed {
		in.listed[p] = true
		in.dotted[o.reading(p)] = append(in.dotted[o.reading(p)], p)
	}
	return in
}

type matcher struct {
	Index
	o     Options
	at    bases
	specs map[string]*SpecResult
	order []string
	odd   []*stray
	runs  int
	first map[string]place
	twice map[string]bool
}

type place struct {
	run int
	doc string
}

type stray struct {
	test string
	why  string
	more int
}

func (m *matcher) problem(test, why string) {
	if i := slices.IndexFunc(m.odd, func(s *stray) bool { return why != "" && s.why == why }); i >= 0 {
		m.odd[i].more++
		return
	}
	m.odd = append(m.odd, &stray{test: test, why: why})
}

func newMatcher(o Options, dir string, in Index) *matcher {
	return &matcher{Index: in, o: o, at: folders(dir), specs: map[string]*SpecResult{}, first: map[string]place{}, twice: map[string]bool{}}
}

func (m *matcher) under(name string) []string {
	for ; name != ""; name = outer(name) {
		if specs := m.dotted[name]; len(specs) > 0 {
			return specs
		}
	}
	return nil
}

func outer(name string) string { return name[:max(0, strings.LastIndexByte(name, '.'))] }

func (m *matcher) files(class string) []string {
	specs := m.under(class)
	if len(specs) == 0 {
		return nil
	}
	for name := class; len(name) > len(m.o.reading(specs[0])); name = outer(name) {
		p := strings.ReplaceAll(name, ".", "/") + path.Ext(specs[0])
		if info, err := os.Stat(filepath.Join(m.at[0], filepath.FromSlash(p))); err == nil && info.Mode().IsRegular() {
			return []string{p}
		}
	}
	return specs
}

func (m *matcher) read(name string, raw []byte) error {
	var root struct {
		XMLName xml.Name
		junitSuite
	}
	err := xml.Unmarshal(raw, &root)
	if errors.Is(err, io.EOF) {
		err = errors.New("the file is empty")
	}
	if err == nil && root.XMLName.Local != "testsuites" && root.XMLName.Local != "testsuite" {
		err = fmt.Errorf("its root is <%s>", root.XMLName.Local)
	}
	if err != nil {
		return refuse(fmt.Sprintf("the command wrote %s, which is no JUnit file: %v", name, err), "write only JUnit files into {results}, and read the log if the runner stopped while it wrote")
	}
	m.runs++
	return m.suite(name, root.junitSuite, owner{run: m.runs})
}

type owner struct {
	file  string
	name  string
	suite string
	run   int
}

func (m *matcher) names(suite string) bool {
	if m.o.Unit == UnitName {
		return len(m.under(m.o.reading(suite))) > 0
	}
	return m.listed[m.at.relative(filePath(suite))]
}

func (m *matcher) suite(name string, s junitSuite, above owner) error {
	hints := above
	hints.suite = s.Name
	if s.File != "" {
		hints.file = s.File
	}
	for _, p := range s.Props {
		if p.Name == "file" && p.Value != "" && s.File == "" {
			hints.file = p.Value
		}
	}
	if m.names(s.Name) {
		m.runs++
		hints.name, hints.run = s.Name, m.runs
	}
	for _, c := range s.Cases {
		if err := m.test(name, c, hints); err != nil {
			return err
		}
	}
	for _, e := range s.Errors {
		m.problem(fmt.Sprintf("%s reports an error outside a test: %s (fix: read the log of the shard)", name, firstLine(e.text())), "")
	}
	for _, inner := range s.Suites {
		if err := m.suite(name, inner, hints); err != nil {
			return err
		}
	}
	return nil
}

func (m *matcher) test(name string, c junitCase, hints owner) error {
	found := m.owners(c, hints)
	if len(found) != 1 {
		why, fix := "names no listed spec", "make the reporter write the spec path in the file attribute, relative to the folder of the step"
		if m.o.Unit == UnitName {
			fix = "make command run only the specs it is given, and list print each name as the runner writes it in classname"
		}
		if len(found) > 1 {
			why, fix = "names "+strings.Join(found, " and "), "make the file, the classname and the suite of each case point at one spec"
		}
		m.problem(fmt.Sprintf("%s: the test %q", name, c.Name), fmt.Sprintf(" (file %q, classname %q, suite %q) %s, so vtc cannot tell which spec ran it (fix: %s)",
			cmp.Or(c.File, hints.file), c.Class, hints.suite, why, fix))
		return nil
	}
	ms, timed, err := milliseconds(c.Time)
	if err != nil {
		return refuse(fmt.Sprintf("%s: the test %q: %v", name, c.Name, err), "write times in seconds, with a point")
	}
	spec := m.specs[found[0]]
	if spec == nil {
		spec = &SpecResult{Path: found[0]}
		m.specs[found[0]] = spec
		m.order = append(m.order, found[0])
	}
	t := testOf(c)
	t.Name = m.caseName(c, found[0])
	m.ranAgain(found[0], hints.suite+"\x00"+t.Name, place{run: hints.run, doc: name})
	if timed {
		sum := value(spec.MS) + ms
		t.MS, spec.MS = &ms, &sum
	}
	spec.Tests = append(spec.Tests, t)
	return nil
}

const (
	fileStep = `{id: ui-chrome, run: npx wdio run chrome.conf.js, split: {by: spec, shards: 4, files: ["test/**/*.js"], each: "--spec {}", command: "JUNIT_DIR={results} npx wdio run chrome.conf.js {specs}"}}`
	nameStep = `{id: unit-net10, run: dotnet test --framework net10.0, split: {by: spec, unit: name, shards: 1, list: ./classes.sh net10.0, each: "FullyQualifiedName~{}.", join: "|", command: "dotnet test --framework net10.0 --filter {specs} --logger 'junit;LogFileName={assembly}.xml' --results-directory {results}"}}`
)

func (o Options) onceEach() string {
	step := fileStep
	if o.Unit == UnitName {
		step = nameStep
	}
	return "make command run each spec once and write its result once; a suite that runs once per browser, project or target framework needs a step for each in vtc.yml, whose command names one, such as " +
		step + " and the same step for the next one"
}

func (m *matcher) ranAgain(spec, test string, now place) {
	key := spec + "\x00" + test
	first, seen := m.first[key]
	switch {
	case !seen:
		m.first[key] = now
	case first.run != now.run && !m.twice[spec]:
		m.twice[spec] = true
		docs := slices.Compact([]string{first.doc, now.doc})
		m.problem(fmt.Sprintf("%s (%s)", spec, strings.Join(docs, ", ")),
			" ran more than once in this shard (fix: "+m.o.onceEach()+")")
	}
}

func (m *matcher) owners(c junitCase, hints owner) []string {
	found := map[string]bool{}
	if m.o.Unit == UnitName {
		for _, spec := range slices.Concat(m.under(m.o.reading(c.Class)), m.under(m.o.reading(hints.name))) {
			found[spec] = true
		}
		return slices.Sorted(maps.Keys(found))
	}
	for _, h := range []string{cmp.Or(c.File, hints.file), c.Class, hints.name} {
		if p := m.at.relative(filePath(h)); h != "" && m.listed[p] {
			found[p] = true
		}
	}
	specs := m.files(cmp.Or(c.Class, c.Name))
	if !slices.ContainsFunc(specs, func(p string) bool { return found[p] }) {
		for _, p := range specs {
			found[p] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

var drive = regexp.MustCompile(`^/[A-Za-z]:/`)

func filePath(s string) string {
	u, err := url.Parse(s)
	switch {
	case err != nil || u.Scheme != "file":
		return s
	case u.Host == ".":
		return filepath.FromSlash(u.Host + u.Path)
	case drive.MatchString(u.Path):
		return filepath.FromSlash(u.Path[1:])
	}
	return filepath.FromSlash(u.Path)
}

var grouped = regexp.MustCompile(`^[0-9]{1,3}(,[0-9]{3})+\.[0-9]+$`)

func milliseconds(given *string) (ms int64, timed bool, err error) {
	if given == nil || *given == "" {
		return 0, false, nil
	}
	v := *given
	if grouped.MatchString(v) {
		v = strings.ReplaceAll(v, ",", "")
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || math.IsNaN(f) || f > 1e9 {
		return 0, false, fmt.Errorf("the time %q", *given)
	}
	return int64(math.Round(f * 1000)), true, nil
}

func testOf(c junitCase) TestResult {
	t := TestResult{Result: Pass}
	bad := slices.Concat(c.Failures, c.Errors)
	flaky := slices.Concat(c.FlakyFailures, c.FlakyErrors)
	switch {
	case len(bad) > 0:
		t.Result, t.Message = Fail, bad[0].text()
		if t.Message == "" {
			t.Message = "failed with no message"
		}
	case len(c.Skipped) > 0:
		t.Result, t.Message = Skip, cmp.Or(plain(c.Skipped[0].Message), plain(c.Skipped[0].Text))
	case c.Status == "notrun" || c.Status == "disabled":
		t.Result = Skip
	case len(flaky) > 0:
		t.Message = flaky[0].text()
		for range flaky {
			t.Attempts = append(t.Attempts, attemptFailed)
		}
		t.Attempts = append(t.Attempts, attemptPassed)
	}
	return t
}

const nameSep = " › "

func (m *matcher) caseName(c junitCase, spec string) string {
	class := strings.TrimPrefix(c.Class, "./")
	if class == spec {
		return c.Name
	}
	read := class
	if m.o.Unit == UnitName {
		read = m.o.reading(class)
	}
	if rest, ok := strings.CutPrefix(read, m.o.reading(spec)); ok && (rest == "" || rest[0] == '.') {
		class = strings.TrimPrefix(rest, ".")
	}
	if class == "" || strings.HasPrefix(c.Name, class) {
		return c.Name
	}
	return class + nameSep + c.Name
}

func (m *matcher) results() Results {
	out := Results{Runner: Name, Specs: []SpecResult{}}
	for _, s := range m.odd {
		if s.more > 0 {
			s.test += fmt.Sprintf(" and %d like it", s.more)
		}
		out.Problems = append(out.Problems, s.test+s.why)
	}
	for _, p := range m.order {
		s := *m.specs[p]
		s.Tests = numbered(s.Tests)
		out.Specs = append(out.Specs, s)
	}
	return out
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

type mergedSuites struct {
	XMLName  xml.Name      `xml:"testsuites"`
	Name     string        `xml:"name,attr"`
	Tests    int           `xml:"tests,attr"`
	Failures int           `xml:"failures,attr"`
	Errors   int           `xml:"errors,attr"`
	Skipped  int           `xml:"skipped,attr"`
	Time     string        `xml:"time,attr"`
	Suites   []mergedSuite `xml:"testsuite"`
}

type mergedSuite struct {
	Name     string       `xml:"name,attr"`
	File     string       `xml:"file,attr,omitempty"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Errors   int          `xml:"errors,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Time     string       `xml:"time,attr"`
	Cases    []mergedCase `xml:"testcase"`
}

type mergedCase struct {
	Name    string       `xml:"name,attr"`
	Class   string       `xml:"classname,attr"`
	File    string       `xml:"file,attr,omitempty"`
	Time    string       `xml:"time,attr"`
	Failure *mergedNote  `xml:"failure"`
	Error   *mergedNote  `xml:"error"`
	Skipped *mergedNote  `xml:"skipped"`
	Flaky   []mergedNote `xml:"flakyFailure"`
}

type mergedNote struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

func note(text string) *mergedNote {
	return &mergedNote{Message: firstLine(text), Text: text}
}

// JUnit writes specs, each one a unit, as one JUnit document, a suite per spec in path order; a spec that failed outside a test holds
// one error case, and only a spec that is a file has a file attribute.
func JUnit(name, unit string, specs []SpecResult) ([]byte, error) {
	root := mergedSuites{Name: name}
	var ms int64
	for _, s := range sortedSpecs(specs) {
		file := s.Path
		if unit == UnitName {
			file = ""
		}
		suite := mergedSuite{Name: s.Path, File: file, Time: seconds(value(s.MS))}
		if s.Error != "" {
			suite.Cases = append(suite.Cases, mergedCase{Name: s.Path, Class: s.Path, File: file, Time: seconds(0), Error: note(s.Error)})
			suite.Errors++
		}
		for _, t := range s.Tests {
			c := mergedCase{Name: t.Name, Class: s.Path, File: file, Time: seconds(value(t.MS))}
			switch {
			case t.Result == Fail:
				c.Failure = note(t.Message)
				suite.Failures++
			case t.Result == Skip:
				c.Skipped = note(t.Message)
				suite.Skipped++
			case t.Flaky():
				for _, a := range t.Attempts {
					if a == attemptFailed {
						c.Flaky = append(c.Flaky, *note(t.Message))
					}
				}
			}
			suite.Cases = append(suite.Cases, c)
		}
		suite.Tests = len(suite.Cases)
		root.Tests += suite.Tests
		root.Failures += suite.Failures
		root.Errors += suite.Errors
		root.Skipped += suite.Skipped
		ms += value(s.MS)
		root.Suites = append(root.Suites, suite)
	}
	root.Time = seconds(ms)
	body, err := xml.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), append(body, '\n')...), nil
}

func sortedSpecs(specs []SpecResult) []SpecResult {
	out := slices.Clone(specs)
	slices.SortStableFunc(out, func(a, b SpecResult) int { return strings.Compare(a.Path, b.Path) })
	return out
}

func seconds(ms int64) string {
	return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64)
}
