package tui

import (
	"bytes"
	"cmp"
	"encoding/json"
)

const (
	maxStreamLine  = 1 << 20
	maxCaptureSize = 4096
	maxCaptures    = 2048
)

type testEvent struct {
	Action     string
	Package    string
	ImportPath string
	Test       string
	Output     string
}

// Stream reads the go test -json stream of one shard in chunks of any size: it counts packages and tests,
// collects the output of each failing test and returns the readable text for the log pane.
type Stream struct {
	id       string
	buf      []byte
	skipping bool
	pkgDone  int
	passed   int
	failed   int
	skipped  int
	tests    map[string][]byte
	pkgs     map[string][]byte
	badPkg   map[string]bool
	out      []byte
	fails    []Failure
	seen     bool
}

// NewStream returns the reader of the stream of shard id.
func NewStream(id string) *Stream {
	return &Stream{id: id, tests: map[string][]byte{}, pkgs: map[string][]byte{}, badPkg: map[string]bool{}}
}

// Seen reports whether the stream has produced any text yet.
func (s *Stream) Seen() bool { return s.seen }

// Feed reads the next chunk and returns the text it holds and the counts so far; lines split across chunks are joined.
func (s *Stream) Feed(data []byte) ([]byte, Progress) {
	s.out, s.fails = s.out[:0], nil
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			s.partial(data)
			break
		}
		s.complete(data[:i])
		data = data[i+1:]
	}
	if len(s.out) > 0 {
		s.seen = true
	}
	return s.out, Progress{ID: s.id, PkgDone: s.pkgDone, Passed: s.passed, Failed: s.failed, Skipped: s.skipped, Failures: s.fails}
}

func (s *Stream) partial(data []byte) {
	if s.skipping {
		return
	}
	if len(s.buf)+len(data) > maxStreamLine {
		s.buf, s.skipping = s.buf[:0], true
		return
	}
	s.buf = append(s.buf, data...)
}

func (s *Stream) complete(rest []byte) {
	if s.skipping {
		s.skipping = false
		return
	}
	line := rest
	if len(s.buf) > 0 {
		line = append(s.buf, rest...)
	}
	s.line(line)
	s.buf = s.buf[:0]
}

func (s *Stream) line(line []byte) {
	if len(line) == 0 {
		return
	}
	var e testEvent
	if line[0] != '{' || json.Unmarshal(line, &e) != nil {
		s.out = append(append(s.out, line...), '\n')
		return
	}
	pkg := cmp.Or(e.Package, e.ImportPath)
	switch e.Action {
	case "output", "build-output":
		s.out = append(s.out, e.Output...)
		s.capture(pkg, e.Test, e.Output)
	case "pass", "fail", "skip":
		s.result(e, pkg)
	}
}

func (s *Stream) capture(pkg, test, text string) {
	if pkg == "" {
		return
	}
	m, key := s.pkgs, pkg
	if test != "" {
		m, key = s.tests, pkg+"\x00"+test
	}
	cur, ok := m[key]
	if !ok && len(m) >= maxCaptures {
		return
	}
	if room := maxCaptureSize - len(cur); room > 0 {
		m[key] = append(cur, text[:min(room, len(text))]...)
	}
}

func (s *Stream) result(e testEvent, pkg string) {
	if e.Test != "" {
		key := pkg + "\x00" + e.Test
		switch e.Action {
		case "pass":
			s.passed++
		case "skip":
			s.skipped++
		default:
			s.failed++
			s.badPkg[pkg] = true
			s.fails = append(s.fails, Failure{ID: s.id, Package: pkg, Test: e.Test, Output: string(s.tests[key])})
		}
		delete(s.tests, key)
		return
	}
	if pkg == "" {
		return
	}
	s.pkgDone++
	if e.Action == "fail" && !s.badPkg[pkg] {
		s.fails = append(s.fails, Failure{ID: s.id, Package: pkg, Output: string(s.pkgs[pkg])})
	}
	delete(s.pkgs, pkg)
	delete(s.badPkg, pkg)
}
