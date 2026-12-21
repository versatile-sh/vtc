package spec

import (
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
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
	if t := plain(n.Text); t != "" {
		return t
	}
	return plain(n.Message)
}

type matcher struct {
	at      bases
	planned map[string]bool
	dotted  map[string][]string
	specs   map[string]*SpecResult
	order   []string
	odd     []string
}

func newMatcher(dir string, planned []string) *matcher {
	m := &matcher{at: folders(dir), planned: map[string]bool{}, dotted: map[string][]string{}, specs: map[string]*SpecResult{}}
	for _, p := range planned {
		m.planned[p] = true
		name := strings.ReplaceAll(strings.TrimSuffix(p, path.Ext(p)), "/", ".")
		m.dotted[name] = append(m.dotted[name], p)
	}
	return m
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
	return m.suite(name, root.junitSuite, owner{})
}

type owner struct {
	file string
	name string
}

func (m *matcher) suite(name string, s junitSuite, above owner) error {
	hints := above
	if s.File != "" {
		hints.file = s.File
	}
	for _, p := range s.Props {
		if p.Name == "file" && p.Value != "" && s.File == "" {
			hints.file = p.Value
		}
	}
	if m.planned[m.at.relative(filePath(s.Name))] {
		hints.name = s.Name
	}
	for _, c := range s.Cases {
		if err := m.test(name, c, hints); err != nil {
			return err
		}
	}
	for _, e := range s.Errors {
		m.odd = append(m.odd, fmt.Sprintf("%s reports an error outside a test: %s (fix: read the log of the shard)", name, firstLine(e.text())))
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
		why := "names no spec of this shard"
		if len(found) > 1 {
			why = "names " + strings.Join(found, " and ")
		}
		m.odd = append(m.odd, fmt.Sprintf("%s: the test %q (file %q, classname %q) %s, so vtc cannot tell which spec ran it (fix: make the reporter write the spec path in the file attribute, relative to the folder of the step)",
			name, c.Name, c.File, c.Class, why))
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
	t := testOf(c, found[0])
	if timed {
		sum := value(spec.MS) + ms
		t.MS, spec.MS = &ms, &sum
	}
	spec.Tests = append(spec.Tests, t)
	return nil
}

func (m *matcher) owners(c junitCase, hints owner) []string {
	found := map[string]bool{}
	for _, h := range []string{cmp.Or(c.File, hints.file), c.Class, hints.name} {
		if p := m.at.relative(filePath(h)); h != "" && m.planned[p] {
			found[p] = true
		}
	}
	class := c.Class
	if class == "" {
		class = c.Name
	}
	for prefix := class; prefix != ""; {
		if specs := m.dotted[prefix]; len(specs) > 0 {
			if !slices.ContainsFunc(specs, func(p string) bool { return found[p] }) {
				for _, p := range specs {
					found[p] = true
				}
			}
			break
		}
		cut := strings.LastIndexByte(prefix, '.')
		if cut < 0 {
			break
		}
		prefix = prefix[:cut]
	}
	out := make([]string, 0, len(found))
	for p := range found {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func filePath(s string) string {
	if u, err := url.Parse(s); err == nil && u.Scheme == "file" {
		return filepath.FromSlash(u.Path)
	}
	return s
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

func testOf(c junitCase, spec string) TestResult {
	t := TestResult{Name: caseName(c, spec), Result: Pass}
	bad := slices.Concat(c.Failures, c.Errors)
	flaky := slices.Concat(c.FlakyFailures, c.FlakyErrors)
	switch {
	case len(bad) > 0:
		t.Result, t.Message = Fail, bad[0].text()
		if t.Message == "" {
			t.Message = "failed with no message"
		}
	case len(c.Skipped) > 0:
		t.Result, t.Message = Skip, plain(c.Skipped[0].Message)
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

func caseName(c junitCase, spec string) string {
	class := strings.TrimPrefix(c.Class, "./")
	dotted := strings.ReplaceAll(strings.TrimSuffix(spec, path.Ext(spec)), "/", ".")
	if rest, ok := strings.CutPrefix(class, dotted); ok && (rest == "" || rest[0] == '.') {
		class = strings.TrimPrefix(rest, ".")
	}
	if class == "" || class == spec || strings.HasPrefix(c.Name, class) {
		return c.Name
	}
	return class + nameSep + c.Name
}

func (m *matcher) results() Results {
	out := Results{Runner: Name, Specs: []SpecResult{}, Problems: m.odd}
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
	File     string       `xml:"file,attr"`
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
	File    string       `xml:"file,attr"`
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

// JUnit writes specs as one JUnit document, a suite per spec in path order; a spec that failed outside a test holds one error case.
func JUnit(name string, specs []SpecResult) ([]byte, error) {
	root := mergedSuites{Name: name}
	var ms int64
	for _, s := range sortedSpecs(specs) {
		suite := mergedSuite{Name: s.Path, File: s.Path, Time: seconds(value(s.MS))}
		if s.Error != "" {
			suite.Cases = append(suite.Cases, mergedCase{Name: s.Path, Class: s.Path, File: s.Path, Time: seconds(0), Error: note(s.Error)})
			suite.Errors++
		}
		for _, t := range s.Tests {
			c := mergedCase{Name: t.Name, Class: s.Path, File: s.Path, Time: seconds(value(t.MS))}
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
