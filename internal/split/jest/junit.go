package jest

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type xmlSuite struct {
	Attrs []xml.Attr `xml:",any,attr"`
	Cases []xmlCase  `xml:"testcase"`
	Inner string     `xml:",innerxml"`
}

type xmlCase struct {
	Attrs   []xml.Attr `xml:",any,attr"`
	Failure *struct{}  `xml:"failure"`
	Error   *struct{}  `xml:"error"`
	Skipped *struct{}  `xml:"skipped"`
	Inner   string     `xml:",innerxml"`
}

func attr(attrs []xml.Attr, name string) string {
	for _, a := range attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func decodeSuites(raw []byte) ([]xmlSuite, error) {
	var root struct {
		XMLName xml.Name
		Suites  []xmlSuite `xml:"testsuite"`
	}
	if err := xml.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("%w: junit xml: %w", ErrInvalidInput, err)
	}
	switch root.XMLName.Local {
	case "testsuites":
		return root.Suites, nil
	case "testsuite":
		var one xmlSuite
		if err := xml.Unmarshal(raw, &one); err != nil {
			return nil, fmt.Errorf("%w: junit xml: %w", ErrInvalidInput, err)
		}
		return []xmlSuite{one}, nil
	}
	return nil, fmt.Errorf("%w: junit root <%s>", ErrInvalidInput, root.XMLName.Local)
}

// ParseJUnit reads a jest-junit document into Results, one file per test file.
// A suite names its file by a file attribute or by a path as its name (JEST_JUNIT_SUITE_NAME={filepath}); any other is refused.
func ParseJUnit(dir string, raw []byte) (Results, error) {
	abs, err := roots(dir)
	if err != nil {
		return Results{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	suites, err := decodeSuites(raw)
	if err != nil {
		return Results{}, err
	}
	var out Results
	index := map[string]int{}
	for _, s := range suites {
		path, err := suitePath(s)
		if err != nil {
			return Results{}, err
		}
		path = relative(abs, path)
		secs, err := seconds(attr(s.Attrs, "time"))
		if err != nil {
			return Results{}, err
		}
		i, seen := index[path]
		if !seen {
			i = len(out.Files)
			index[path] = i
			out.Files = append(out.Files, FileResult{Path: path, Status: StatusPassed})
		}
		f := &out.Files[i]
		f.End += secs.Milliseconds()
		for _, c := range s.Cases {
			t := TestResult{Name: attr(c.Attrs, "name"), Status: StatusPassed}
			d, err := seconds(attr(c.Attrs, "time"))
			if err != nil {
				return Results{}, err
			}
			t.Duration, t.Timed = d, true
			switch {
			case c.Failure != nil || c.Error != nil:
				t.Status = StatusFailed
				f.Status = StatusFailed
			case c.Skipped != nil:
				t.Status = StatusPending
				t.Timed = false
			}
			f.Tests = append(f.Tests, t)
		}
	}
	return out, nil
}

func suitePath(s xmlSuite) (string, error) {
	if p := attr(s.Attrs, "file"); p != "" {
		return p, nil
	}
	for _, c := range s.Cases {
		if p := attr(c.Attrs, "file"); p != "" {
			return p, nil
		}
	}
	if name := attr(s.Attrs, "name"); filepath.Ext(name) != "" && !strings.ContainsAny(name, " \t") {
		return name, nil
	}
	return "", fmt.Errorf("%w: junit suite %q names no file; use JEST_JUNIT_SUITE_NAME={filepath} or addFileAttribute", ErrInvalidInput, attr(s.Attrs, "name"))
}

func seconds(v string) (d time.Duration, err error) {
	if v == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%w: junit time %q", ErrInvalidInput, v)
	}
	return time.Duration(math.Round(f*1000)) * time.Millisecond, nil
}

type mergedCase struct {
	key     string
	skipped bool
	failed  bool
	errored bool
	raw     string
}

type mergedSuite struct {
	attrs map[string]string
	time  time.Duration
	cases map[string]mergedCase
	props []string
	outs  []string
	errs  []string
	other []string
}

func caseXML(c xmlCase) (string, error) {
	var b strings.Builder
	b.WriteString("<testcase")
	for _, a := range c.Attrs {
		fmt.Fprintf(&b, " %s=\"", a.Name.Local)
		if err := xml.EscapeText(&b, []byte(a.Value)); err != nil {
			return "", err
		}
		b.WriteByte('"')
	}
	b.WriteString(">")
	b.WriteString(c.Inner)
	b.WriteString("</testcase>")
	return b.String(), nil
}

func better(a, b mergedCase) bool {
	if a.skipped != b.skipped {
		return !a.skipped
	}
	return a.raw < b.raw
}

var recomputed = map[string]bool{"tests": true, "failures": true, "errors": true, "skipped": true, "disabled": true, "time": true, "timestamp": true}

// MergeJUnit joins jest-junit documents into one <testsuites>, one suite per file in path order.
// A test seen in several parts counts once and a run beats a skip; totals are recomputed from the merged cases.
func MergeJUnit(parts ...[]byte) ([]byte, error) {
	suites := map[string]*mergedSuite{}
	for _, raw := range parts {
		parsed, err := decodeSuites(raw)
		if err != nil {
			return nil, err
		}
		for _, s := range parsed {
			if err := foldSuite(suites, s); err != nil {
				return nil, err
			}
		}
	}
	keys := slices.Sorted(maps.Keys(suites))
	var b bytes.Buffer
	var total struct {
		tests, failures, errors int
		time                    time.Duration
	}
	var body bytes.Buffer
	for _, k := range keys {
		s := suites[k]
		var tests, failures, errs, skipped int
		for _, ck := range slices.Sorted(maps.Keys(s.cases)) {
			c := s.cases[ck]
			tests++
			switch {
			case c.failed:
				failures++
			case c.errored:
				errs++
			case c.skipped:
				skipped++
			}
		}
		total.tests += tests
		total.failures += failures
		total.errors += errs
		total.time += s.time
		body.WriteString("  <testsuite")
		for _, name := range slices.Sorted(maps.Keys(s.attrs)) {
			fmt.Fprintf(&body, " %s=\"", name)
			if err := xml.EscapeText(&body, []byte(s.attrs[name])); err != nil {
				return nil, err
			}
			body.WriteByte('"')
		}
		fmt.Fprintf(&body, " errors=\"%d\" failures=\"%d\" skipped=\"%d\" time=\"%s\" tests=\"%d\">\n", errs, failures, skipped, formatSeconds(s.time), tests)
		if len(s.props) > 0 {
			body.WriteString("    <properties>" + strings.Join(s.props, "") + "</properties>\n")
		}
		for _, ck := range slices.Sorted(maps.Keys(s.cases)) {
			body.WriteString("    " + s.cases[ck].raw + "\n")
		}
		for _, o := range s.other {
			body.WriteString("    " + o + "\n")
		}
		if len(s.outs) > 0 {
			body.WriteString("    <system-out>" + strings.Join(s.outs, "\n") + "</system-out>\n")
		}
		if len(s.errs) > 0 {
			body.WriteString("    <system-err>" + strings.Join(s.errs, "\n") + "</system-err>\n")
		}
		body.WriteString("  </testsuite>\n")
	}
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, "<testsuites name=\"jest tests\" tests=\"%d\" failures=\"%d\" errors=\"%d\" time=\"%s\">\n", total.tests, total.failures, total.errors, formatSeconds(total.time))
	b.Write(body.Bytes())
	b.WriteString("</testsuites>\n")
	return b.Bytes(), nil
}

func formatSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
}

func foldSuite(suites map[string]*mergedSuite, s xmlSuite) error {
	path, err := suitePath(s)
	if err != nil {
		path = attr(s.Attrs, "name")
	}
	key := path + "\x00" + attr(s.Attrs, "name")
	secs, err := seconds(attr(s.Attrs, "time"))
	if err != nil {
		return err
	}
	m := suites[key]
	if m == nil {
		m = &mergedSuite{cases: map[string]mergedCase{}, attrs: map[string]string{}}
		suites[key] = m
	}
	for _, a := range s.Attrs {
		if prev, ok := m.attrs[a.Name.Local]; !recomputed[a.Name.Local] && (!ok || a.Value < prev) {
			m.attrs[a.Name.Local] = a.Value
		}
	}
	m.time += secs
	extras, err := extraElements(s.Inner)
	if err != nil {
		return err
	}
	for _, e := range extras {
		inner := elementInner(e)
		switch {
		case strings.HasPrefix(e, "<properties"):
			if !slices.Contains(m.props, inner) {
				m.props = append(m.props, inner)
				slices.Sort(m.props)
			}
		case strings.HasPrefix(e, "<system-out"):
			m.outs = append(m.outs, inner)
			slices.Sort(m.outs)
		case strings.HasPrefix(e, "<system-err"):
			m.errs = append(m.errs, inner)
			slices.Sort(m.errs)
		default:
			m.other = append(m.other, e)
			slices.Sort(m.other)
		}
	}
	seen := map[string]int{}
	for _, c := range s.Cases {
		id := attr(c.Attrs, "classname") + "\x00" + attr(c.Attrs, "name")
		seen[id]++
		raw, err := caseXML(c)
		if err != nil {
			return err
		}
		mc := mergedCase{
			key: fmt.Sprintf("%s\x00%d", id, seen[id]), skipped: c.Skipped != nil,
			failed: c.Failure != nil, errored: c.Error != nil, raw: raw,
		}
		if prev, ok := m.cases[mc.key]; !ok || better(mc, prev) {
			m.cases[mc.key] = mc
		}
	}
	return nil
}

func extraElements(inner string) ([]string, error) {
	wrapped := "<r>" + inner + "</r>"
	dec := xml.NewDecoder(strings.NewReader(wrapped))
	var out []string
	depth := 0
	for {
		before := dec.InputOffset()
		tok, err := dec.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return nil, fmt.Errorf("%w: junit suite content: %w", ErrInvalidInput, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth != 2 || t.Name.Local == "testcase" {
				continue
			}
			for d := 1; d > 0; {
				next, err := dec.RawToken()
				if err != nil {
					return nil, fmt.Errorf("%w: junit suite content: %w", ErrInvalidInput, err)
				}
				switch next.(type) {
				case xml.StartElement:
					d++
				case xml.EndElement:
					d--
				}
			}
			depth--
			out = append(out, strings.TrimSpace(wrapped[before:dec.InputOffset()]))
		case xml.EndElement:
			depth--
		}
	}
}

func elementInner(raw string) string {
	open := strings.Index(raw, ">")
	if open < 0 || strings.HasSuffix(raw[:open+1], "/>") {
		return ""
	}
	end := strings.LastIndex(raw, "</")
	if end < open {
		return ""
	}
	return raw[open+1 : end]
}

// TrimJUnit drops from the jest-junit document of a cut group the skipped test cases it does not own, which jest-junit
// lists for every name the group's pattern filtered out; the result is a merged document with recomputed totals.
func TrimJUnit(raw []byte, owns func(name string) bool) ([]byte, error) {
	suites, err := decodeSuites(raw)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("<testsuites>")
	for _, s := range suites {
		b.WriteString("<testsuite")
		for _, a := range s.Attrs {
			fmt.Fprintf(&b, " %s=\"", a.Name.Local)
			if err := xml.EscapeText(&b, []byte(a.Value)); err != nil {
				return nil, err
			}
			b.WriteByte('"')
		}
		b.WriteString(">")
		for _, c := range s.Cases {
			if c.Skipped != nil && !owns(strings.TrimSpace(attr(c.Attrs, "name"))) {
				continue
			}
			x, err := caseXML(c)
			if err != nil {
				return nil, err
			}
			b.WriteString(x)
		}
		extras, err := extraElements(s.Inner)
		if err != nil {
			return nil, err
		}
		b.WriteString(strings.Join(extras, ""))
		b.WriteString("</testsuite>")
	}
	b.WriteString("</testsuites>")
	return MergeJUnit([]byte(b.String()))
}
