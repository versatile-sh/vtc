package jest

import (
	"bytes"
	"encoding/xml"
	"fmt"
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
	abs, err := filepath.Abs(dir)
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

var summed = []string{"tests", "failures", "errors", "skipped", "disabled"}

// MergeJUnit joins jest-junit documents into one <testsuites>: suites in path order, totals and time summed.
// The same inputs give the same bytes in any order.
func MergeJUnit(parts ...[]byte) ([]byte, error) {
	var all []xmlSuite
	for _, raw := range parts {
		suites, err := decodeSuites(raw)
		if err != nil {
			return nil, err
		}
		all = append(all, suites...)
	}
	slices.SortStableFunc(all, func(a, b xmlSuite) int {
		return strings.Compare(sortKey(a), sortKey(b))
	})
	totals := map[string]int{}
	var secs float64
	for _, s := range all {
		for _, name := range summed {
			if v := attr(s.Attrs, name); v != "" {
				n, err := strconv.Atoi(v)
				if err != nil || n < 0 {
					return nil, fmt.Errorf("%w: junit %s %q", ErrInvalidInput, name, v)
				}
				totals[name] += n
			}
		}
		if v := attr(s.Attrs, "time"); v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 {
				return nil, fmt.Errorf("%w: junit time %q", ErrInvalidInput, v)
			}
			secs += f
		}
	}
	var b bytes.Buffer
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, "<testsuites name=\"jest tests\" tests=\"%d\" failures=\"%d\" errors=\"%d\" time=\"%s\">\n",
		totals["tests"], totals["failures"], totals["errors"], strconv.FormatFloat(secs, 'f', 3, 64))
	for _, s := range all {
		b.WriteString("  <testsuite")
		for _, a := range s.Attrs {
			if a.Name.Local == "timestamp" {
				continue
			}
			fmt.Fprintf(&b, " %s=\"", a.Name.Local)
			if err := xml.EscapeText(&b, []byte(a.Value)); err != nil {
				return nil, err
			}
			b.WriteByte('"')
		}
		b.WriteString(">")
		b.WriteString(s.Inner)
		b.WriteString("</testsuite>\n")
	}
	b.WriteString("</testsuites>\n")
	return b.Bytes(), nil
}

func sortKey(s xmlSuite) string {
	path, err := suitePath(s)
	if err != nil {
		path = attr(s.Attrs, "name")
	}
	return path + "\x00" + attr(s.Attrs, "name")
}
