package playwright

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"fmt"
	"slices"
	"strings"
	"time"
)

type junitDoc struct {
	XMLName  xml.Name     `xml:"testsuites"`
	ID       string       `xml:"id,attr"`
	Name     string       `xml:"name,attr"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Errors   int          `xml:"errors,attr"`
	Time     float64      `xml:"time,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name      string      `xml:"name,attr"`
	Timestamp string      `xml:"timestamp,attr"`
	Hostname  string      `xml:"hostname,attr"`
	Tests     int         `xml:"tests,attr"`
	Failures  int         `xml:"failures,attr"`
	Skipped   int         `xml:"skipped,attr"`
	Time      float64     `xml:"time,attr"`
	Errors    int         `xml:"errors,attr"`
	Cases     []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string  `xml:"name,attr"`
	Classname string  `xml:"classname,attr"`
	Time      float64 `xml:"time,attr"`
	Inner     string  `xml:",innerxml"`
}

func readJUnit(raw []byte) (junitDoc, error) {
	var doc junitDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return junitDoc{}, fmt.Errorf("%w: junit report: %w", ErrInvalidInput, err)
	}
	return doc, nil
}

// MergeJUnit joins the JUnit documents of many shards into one: testsuites with the same file and project are summed.
// The same inputs give the same bytes in any order; the root time is the longest shard's.
func MergeJUnit(docs [][]byte) ([]byte, error) {
	out := junitDoc{}
	at := map[string]int{}
	for _, raw := range docs {
		d, err := readJUnit(raw)
		if err != nil {
			return nil, err
		}
		out.Time = max(out.Time, d.Time)
		if out.ID == "" {
			out.ID, out.Name = d.ID, d.Name
		}
		for _, s := range d.Suites {
			key := s.Hostname + "\x00" + s.Name
			i, ok := at[key]
			if !ok {
				i = len(out.Suites)
				at[key] = i
				out.Suites = append(out.Suites, junitSuite{Name: s.Name, Hostname: s.Hostname, Timestamp: s.Timestamp})
			}
			m := &out.Suites[i]
			m.Tests += s.Tests
			m.Failures += s.Failures
			m.Skipped += s.Skipped
			m.Errors += s.Errors
			m.Time += s.Time
			if m.Timestamp == "" || s.Timestamp != "" && s.Timestamp < m.Timestamp {
				m.Timestamp = s.Timestamp
			}
			m.Cases = append(m.Cases, s.Cases...)
		}
	}
	slices.SortFunc(out.Suites, func(a, b junitSuite) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Hostname, b.Hostname))
	})
	for i := range out.Suites {
		s := &out.Suites[i]
		slices.SortStableFunc(s.Cases, func(a, b junitCase) int { return strings.Compare(a.Name, b.Name) })
		out.Tests += s.Tests
		out.Failures += s.Failures
		out.Skipped += s.Skipped
		out.Errors += s.Errors
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, fmt.Errorf("merge junit: %w", err)
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// ReadJUnit reads a JUnit document and matches each testcase to a listed test by project, file and title path.
// A testcase time adds every attempt, so a retried test reads slower than in the JSON report; unmatched counts the cases the listing lacks.
func ReadJUnit(raw []byte, l Listing) ([]Result, int, error) {
	doc, err := readJUnit(raw)
	if err != nil {
		return nil, 0, err
	}
	byKey := make(map[string]string, len(l.Tests))
	for _, t := range l.Tests {
		byKey[t.Project+"\x00"+t.File+"\x00"+t.Title] = t.ID
	}
	var out []Result
	unmatched := 0
	for _, s := range doc.Suites {
		for _, c := range s.Cases {
			id, ok := byKey[s.Hostname+"\x00"+s.Name+"\x00"+c.Name]
			if !ok {
				unmatched++
				continue
			}
			r := Result{ID: id, Outcome: OutcomePassed, Duration: time.Duration(c.Time * float64(time.Second)), Attempts: 1}
			switch {
			case strings.Contains(c.Inner, "<failure") || strings.Contains(c.Inner, "<error"):
				r.Outcome = OutcomeFailed
			case strings.Contains(c.Inner, "<skipped"):
				r.Outcome = OutcomeSkipped
			}
			out = append(out, r)
		}
	}
	return out, unmatched, nil
}
