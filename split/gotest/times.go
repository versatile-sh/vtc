package gotest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
)

// Times holds recorded elapsed time per package and per top-level test of each package.
type Times struct {
	Packages map[string]time.Duration
	Tests    map[string]map[string]time.Duration
}

// Event is the part of one go test -json line that unit times read.
type Event struct {
	Action      string
	Package     string
	Test        string
	Output      string
	Elapsed     *float64
	FailedBuild string
}

// ReadTimes parses a go test -json stream or a plain go test log; subtests fold into their top-level test.
// Build failures and cached replays give no time; a package without test files is recorded at zero.
func ReadTimes(r io.Reader) (Times, error) {
	tr := NewTimesReader()
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			tr.Line(line)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Times{}, fmt.Errorf("read test times: %w", err)
		}
	}
	return tr.Times(), nil
}

// TimesReader folds the lines of a go test -json stream or a plain go test log into Times, one line at a time.
type TimesReader struct {
	t        Times
	plain    map[string]time.Duration
	subtests map[string]map[string]time.Duration
	cached   map[string]bool
}

// NewTimesReader returns an empty TimesReader.
func NewTimesReader() *TimesReader {
	return &TimesReader{
		t:     Times{Packages: map[string]time.Duration{}, Tests: map[string]map[string]time.Duration{}},
		plain: map[string]time.Duration{}, subtests: map[string]map[string]time.Duration{}, cached: map[string]bool{},
	}
}

// Line adds one line, decoding it when it is a JSON event and reading it as plain go test output otherwise.
func (r *TimesReader) Line(line []byte) {
	trimmed := bytes.TrimSpace(line)
	var e Event
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &e) == nil {
		r.Event(e)
		return
	}
	r.text(string(trimmed))
}

// Event adds a line the caller already decoded as JSON, sparing a second decode.
func (r *TimesReader) Event(e Event) {
	if e.Action == "output" && e.Test == "" {
		if pkg := cachedPackage(strings.Fields(e.Output)); pkg != "" {
			r.cached[pkg] = true
		}
	}
	if e.Action == "skip" && e.Test == "" && e.Package != "" {
		r.t.Packages[e.Package] += 0
		return
	}
	if (e.Action != "pass" && e.Action != "fail") || e.Package == "" || e.Elapsed == nil || e.FailedBuild != "" {
		return
	}
	d := seconds(*e.Elapsed)
	top, rest, isSub := strings.Cut(e.Test, "/")
	switch {
	case e.Test == "":
		r.t.Packages[e.Package] += d
	case isSub && strings.Contains(rest, "/"):
	case isSub:
		if r.subtests[e.Package] == nil {
			r.subtests[e.Package] = map[string]time.Duration{}
		}
		r.subtests[e.Package][top] += d
	default:
		r.t.test(e.Package, e.Test, d)
	}
}

func (r *TimesReader) text(line string) {
	fields := strings.Fields(line)
	if pkg := cachedPackage(fields); pkg != "" {
		r.cached[pkg] = true
	}
	if len(fields) >= 3 && fields[0] == "?" && fields[2] == "[no" {
		r.plain[fields[1]] += 0
		return
	}
	if len(fields) < 3 || (fields[0] != "ok" && fields[0] != "FAIL") {
		return
	}
	d, err := time.ParseDuration(fields[2])
	if err != nil {
		return
	}
	r.plain[fields[1]] += d
}

// Times folds subtests and plain log times in and drops cached packages; call it once, after the last line.
func (r *TimesReader) Times() Times {
	t := r.t
	for pkg, d := range r.plain {
		if _, ok := t.Packages[pkg]; !ok {
			t.Packages[pkg] = d
		}
	}
	for pkg, tests := range r.subtests {
		for name, d := range tests {
			if _, ok := t.Tests[pkg][name]; !ok {
				t.test(pkg, name, d)
			}
		}
	}
	for pkg := range r.cached {
		delete(t.Packages, pkg)
		delete(t.Tests, pkg)
	}
	return t
}

func cachedPackage(fields []string) string {
	if len(fields) >= 3 && (fields[0] == "ok" || fields[0] == "FAIL") && fields[2] == "(cached)" {
		return fields[1]
	}
	return ""
}

func (t Times) test(pkg, name string, d time.Duration) {
	if t.Tests[pkg] == nil {
		t.Tests[pkg] = map[string]time.Duration{}
	}
	t.Tests[pkg][name] += d
}

func seconds(s float64) time.Duration {
	return time.Duration(math.Round(s * float64(time.Second)))
}
