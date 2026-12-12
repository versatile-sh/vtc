// Package junit turns go test -json streams into JUnit XML and a Markdown CI summary.
package junit

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Stream is one go test -json stream.
type Stream struct {
	// Name is the shard label. Empty leaves the stream out of the Summary shard table.
	Name string
	// Reader is the go test -json bytes.
	Reader io.Reader
}

// Gap is one planned result no shard produced: a missing record or a unit that ran in no shard.
type Gap struct {
	// Name is the testcase name, a shard label or a unit id.
	Name string
	// Message is the error text shown in the report.
	Message string
}

// JUnit renders streams as JUnit XML, one testsuite per package and one testcase per test.
// The same events produce the same bytes in any stream order.
func JUnit(streams ...Stream) ([]byte, error) {
	return junitDoc(nil, streams)
}

// JUnitWithGaps renders streams as JUnit XML and adds one <error> testcase per gap.
// The same events and gaps produce the same bytes in any stream order.
func JUnitWithGaps(gaps []Gap, streams ...Stream) ([]byte, error) {
	return junitDoc(gaps, streams)
}

// Options shape both reports from the same outcome.
type Options struct {
	// Gaps are planned results no stream produced, shown as one error testcase each.
	Gaps []Gap
	// Flaky turns every failed test into a flaky one: a pass that carries its failure, which does not count as failed.
	Flaky bool
}

// JUnitWith renders streams as JUnit XML under opts.
func JUnitWith(opts Options, streams ...Stream) ([]byte, error) {
	m, err := build(opts, streams)
	if err != nil {
		return nil, err
	}
	return m.xml(), nil
}

func junitDoc(gaps []Gap, streams []Stream) ([]byte, error) {
	return JUnitWith(Options{Gaps: gaps}, streams...)
}

func build(opts Options, streams []Stream) (model, error) {
	m, err := assemble(streams)
	if err != nil {
		return model{}, fmt.Errorf("junit: %w", err)
	}
	if opts.Flaky {
		for i := range m.suites {
			for j := range m.suites[i].cases {
				if m.suites[i].cases[j].status == "fail" {
					m.suites[i].cases[j].status = "flaky"
				}
			}
		}
	}
	if s, ok := gapSuite(opts.Gaps); ok {
		m.suites = append(m.suites, s)
	}
	return m, nil
}

const gapSuiteName = "shinsoku"

func gapSuite(gaps []Gap) (suite, bool) {
	var cases []cas
	for _, g := range gaps {
		name, msg := g.Name, g.Message
		if name == "" {
			name = msg
		}
		if msg == "" {
			msg = name
		}
		if name == "" {
			continue
		}
		cases = append(cases, cas{name: name, status: "error", output: msg})
	}
	if len(cases) == 0 {
		return suite{}, false
	}
	slices.SortFunc(cases, compareCases)
	return suite{name: gapSuiteName, cases: cases, gap: true}, true
}

const maxLine = 16 << 20

type event struct {
	Time        time.Time
	Action      string
	Package     string
	ImportPath  string
	Test        string
	Elapsed     float64
	Output      string
	FailedBuild string
}

func (e event) pkg() string {
	if e.Package != "" {
		return e.Package
	}
	if e.ImportPath != "" {
		return e.ImportPath
	}
	return e.FailedBuild
}

type world struct {
	pkgs map[string]*pkg
}

type pkg struct {
	name    string
	open    map[string][]*testRun
	tests   []*testRun
	out     strings.Builder
	elapsed []float64
	failed  bool
	passed  bool
	build   bool
	done    bool
}

type testRun struct {
	name    string
	status  string
	elapsed float64
	out     strings.Builder
	start   time.Time
	end     time.Time
}

type model struct {
	suites []suite
	shards []shard
}

type suite struct {
	name    string
	elapsed float64
	cases   []cas
	gap     bool
}

type cas struct {
	name    string
	status  string
	output  string
	elapsed float64
	build   bool
}

type shard struct {
	name     string
	wall     float64
	index    int
	labelled bool
}

func assemble(streams []Stream) (model, error) {
	w := &world{pkgs: map[string]*pkg{}}
	m := model{}
	for i, st := range streams {
		events, trailing, err := readEvents(st.Reader)
		if err != nil {
			return model{}, fmt.Errorf("stream %s: %w", streamName(st, i), err)
		}
		sh := ingest(w, events, trailing)
		sh.name = st.Name
		sh.index = i
		sh.labelled = st.Name != ""
		m.shards = append(m.shards, sh)
	}
	names := make([]string, 0, len(w.pkgs))
	for name := range w.pkgs {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		m.suites = append(m.suites, w.pkgs[name].suite())
	}
	return m, nil
}

func streamName(st Stream, i int) string {
	if st.Name != "" {
		return strconv.Quote(st.Name)
	}
	return "#" + strconv.Itoa(i+1)
}

func readEvents(r io.Reader) ([]event, string, error) {
	if r == nil {
		return nil, "", errors.New("nil reader")
	}
	br := bufio.NewReader(r)
	var (
		events []event
		trail  bytes.Buffer
		broke  bool
		lineNo int
	)
	for {
		line, err := readLine(br)
		if len(bytes.TrimSpace(line)) > 0 {
			lineNo++
			trim := bytes.TrimSpace(line)
			if !broke && len(trim) > 0 && trim[0] == '{' && json.Valid(trim) {
				var ev event
				if uerr := json.Unmarshal(trim, &ev); uerr != nil {
					return nil, "", fmt.Errorf("line %d: %w", lineNo, uerr)
				}
				events = append(events, ev)
			} else if len(events) == 0 {
				return nil, "", fmt.Errorf("line %d: not a go test JSON stream", lineNo)
			} else if json.Valid(trim) && trim[0] == '{' {
				return nil, "", fmt.Errorf("line %d: JSON event after non-JSON output", lineNo)
			} else {
				broke = true
				trail.Write(line)
			}
		} else if broke && len(line) > 0 {
			trail.Write(line)
		}
		if errors.Is(err, io.EOF) {
			return events, trail.String(), nil
		}
		if err != nil {
			return nil, "", err
		}
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxLine {
			return nil, fmt.Errorf("line longer than %d bytes", maxLine)
		}
		buf = append(buf, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}

func ingest(w *world, events []event, trailing string) shard {
	var sh shard
	var first, last time.Time
	var hasTime bool
	var elapsed []float64
	var recent *testRun
	var lastPkg *pkg
	for _, ev := range events {
		if !ev.Time.IsZero() {
			if !hasTime {
				first = ev.Time
				hasTime = true
			}
			last = ev.Time
		}
		name := ev.pkg()
		if name == "" {
			continue
		}
		p := w.ensure(name)
		lastPkg = p
		switch strings.ToLower(ev.Action) {
		case "output", "build-output":
			if t := p.addOutput(ev.Test, ev.Output, ev.Time); t != nil {
				recent = t
			}
		case "run":
			if ev.Test == "" {
				continue
			}
			recent = p.startTest(ev.Test, ev.Time)
		case "pass", "fail", "skip":
			if ev.Test == "" {
				p.finishPackage(strings.ToLower(ev.Action), ev.Elapsed, ev.FailedBuild)
				elapsed = append(elapsed, ev.Elapsed)
				continue
			}
			recent = p.finishTest(ev.Test, strings.ToLower(ev.Action), ev.Elapsed, ev.Time)
		case "build-fail":
			p.build = true
			p.failed = true
			p.passed = false
		}
	}
	if trailing != "" {
		switch {
		case recent != nil:
			recent.write(trailing)
		case lastPkg != nil:
			lastPkg.out.WriteString(trailing)
			if !lastPkg.passed {
				lastPkg.failed = true
			}
		}
	}
	sh.wall = sumSorted(elapsed)
	if hasTime && last.After(first) {
		sh.wall = last.Sub(first).Seconds()
	}
	return sh
}

func (w *world) ensure(name string) *pkg {
	if p, ok := w.pkgs[name]; ok {
		return p
	}
	p := &pkg{name: name, open: map[string][]*testRun{}}
	w.pkgs[name] = p
	return p
}

func (p *pkg) startTest(name string, when time.Time) *testRun {
	t := &testRun{name: name, start: when}
	t.touch(when)
	p.tests = append(p.tests, t)
	p.open[name] = append(p.open[name], t)
	return t
}

func (p *pkg) addOutput(test, text string, when time.Time) *testRun {
	if test == "" {
		p.out.WriteString(text)
		return nil
	}
	t := p.active(test)
	if t == nil {
		t = p.startTest(test, when)
	}
	t.write(text)
	t.touch(when)
	return t
}

func (p *pkg) finishTest(name, action string, elapsed float64, when time.Time) *testRun {
	t := p.pop(name)
	if t == nil {
		t = &testRun{name: name, start: when}
		p.tests = append(p.tests, t)
	}
	t.status = action
	t.elapsed = elapsed
	t.touch(when)
	if action == "fail" {
		p.failed = true
		p.passed = false
	}
	return t
}

func (p *pkg) finishPackage(action string, elapsed float64, failedBuild string) {
	p.elapsed = append(p.elapsed, elapsed)
	if failedBuild != "" {
		p.build = true
	}
	if action == "fail" || failedBuild != "" {
		p.failed = true
		p.passed = false
		return
	}
	if action == "pass" {
		p.passed = true
	}
}

func (p *pkg) active(name string) *testRun {
	stack := p.open[name]
	if len(stack) == 0 {
		return nil
	}
	return stack[len(stack)-1]
}

func (p *pkg) pop(name string) *testRun {
	stack := p.open[name]
	if len(stack) == 0 {
		return nil
	}
	t := stack[len(stack)-1]
	stack = stack[:len(stack)-1]
	if len(stack) == 0 {
		delete(p.open, name)
	} else {
		p.open[name] = stack
	}
	return t
}

func (t *testRun) touch(when time.Time) {
	if when.IsZero() {
		return
	}
	if t.start.IsZero() {
		t.start = when
	}
	t.end = when
}

func (t *testRun) write(s string) {
	if s == "" {
		return
	}
	if t.out.Len() > 0 && !strings.HasSuffix(t.out.String(), "\n") && !strings.HasPrefix(s, "\n") {
		t.out.WriteByte('\n')
	}
	t.out.WriteString(s)
}

func (p *pkg) suite() suite {
	p.close()
	out := suite{name: p.name}
	failed := 0
	for _, t := range p.tests {
		if t.status == "fail" {
			failed++
		}
		out.cases = append(out.cases, cas{
			name: t.name, status: t.status, output: t.out.String(), elapsed: t.elapsed,
		})
	}
	if p.failed && failed == 0 {
		out.cases = append(out.cases, cas{
			name: p.name, status: "fail", output: p.out.String(), elapsed: sumSorted(p.elapsed), build: p.build,
		})
	}
	slices.SortFunc(out.cases, compareCases)
	if len(p.elapsed) > 0 {
		out.elapsed = sumSorted(p.elapsed)
	} else {
		for _, c := range out.cases {
			out.elapsed += c.elapsed
		}
	}
	return out
}

func compareCases(a, b cas) int {
	if c := strings.Compare(a.name, b.name); c != 0 {
		return c
	}
	if c := strings.Compare(seconds(a.elapsed), seconds(b.elapsed)); c != 0 {
		return c
	}
	if c := strings.Compare(a.status, b.status); c != 0 {
		return c
	}
	if c := strings.Compare(a.output, b.output); c != 0 {
		return c
	}
	return cmp.Compare(boolRank(a.build), boolRank(b.build))
}

func boolRank(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (p *pkg) close() {
	if p.done {
		return
	}
	p.done = true
	for _, t := range p.tests {
		if t.status != "" {
			continue
		}
		t.status = "fail"
		if t.elapsed == 0 && !t.start.IsZero() && t.end.After(t.start) {
			t.elapsed = t.end.Sub(t.start).Seconds()
		}
		if strings.TrimSpace(t.out.String()) == "" {
			t.write("test binary exited before the test finished\n")
		}
		p.failed = true
		p.passed = false
	}
}

func sumSorted(xs []float64) float64 {
	cp := slices.Clone(xs)
	slices.Sort(cp)
	var s float64
	for _, v := range cp {
		s += v
	}
	return s
}

func seconds(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		v = 0
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func firstLine(output string) string {
	var first, compiler, banner string
	for _, line := range strings.Split(output, "\n") {
		trim := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if trim == "" || strings.HasPrefix(trim, "=== ") {
			continue
		}
		if strings.HasPrefix(trim, "--- PASS:") || strings.HasPrefix(trim, "--- BENCH:") {
			continue
		}
		if strings.HasPrefix(trim, "--- FAIL:") || strings.HasPrefix(trim, "--- SKIP:") {
			if banner == "" {
				banner = trim
			}
			continue
		}
		if first == "" {
			first = trim
		}
		if compiler == "" && isDiagnostic(trim) {
			compiler = trim
		}
	}
	if compiler != "" {
		return compiler
	}
	if first != "" {
		return first
	}
	return banner
}

func isDiagnostic(line string) bool {
	i := strings.Index(line, ".go:")
	if i < 0 {
		return false
	}
	rest := line[i+len(".go:"):]
	if rest == "" || rest[0] < '0' || rest[0] > '9' {
		return false
	}
	for len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
		rest = rest[1:]
	}
	return strings.HasPrefix(rest, ":")
}

func escape(s string) string {
	var b bytes.Buffer
	if err := xml.EscapeText(&b, []byte(s)); err != nil {
		return ""
	}
	return b.String()
}

func (m model) xml() []byte {
	var tests, failures, errors, skipped int
	var elapsed float64
	for _, s := range m.suites {
		nt, nf, ne, ns := tally(s.cases)
		tests += nt
		failures += nf
		errors += ne
		skipped += ns
		elapsed += s.elapsed
	}
	var b bytes.Buffer
	b.WriteString(xml.Header)
	if len(m.suites) == 0 {
		fmt.Fprintf(&b, "<testsuites tests=\"0\" failures=\"0\" errors=\"0\" skipped=\"0\" time=\"%s\"/>\n", seconds(elapsed))
		return b.Bytes()
	}
	fmt.Fprintf(&b, "<testsuites tests=\"%d\" failures=\"%d\" errors=\"%d\" skipped=\"%d\" time=\"%s\">\n", tests, failures, errors, skipped, seconds(elapsed))
	for _, s := range m.suites {
		nt, nf, ne, ns := tally(s.cases)
		if len(s.cases) == 0 {
			fmt.Fprintf(&b, "  <testsuite name=\"%s\" tests=\"0\" failures=\"0\" errors=\"0\" skipped=\"0\" time=\"%s\"/>\n", escape(s.name), seconds(s.elapsed))
			continue
		}
		fmt.Fprintf(&b, "  <testsuite name=\"%s\" tests=\"%d\" failures=\"%d\" errors=\"%d\" skipped=\"%d\" time=\"%s\">\n", escape(s.name), nt, nf, ne, ns, seconds(s.elapsed))
		for _, c := range s.cases {
			writeCase(&b, s.name, c)
		}
		b.WriteString("  </testsuite>\n")
	}
	b.WriteString("</testsuites>\n")
	return b.Bytes()
}

func tally(cases []cas) (tests, failures, errors, skipped int) {
	tests = len(cases)
	for _, c := range cases {
		switch c.status {
		case "fail":
			failures++
		case "error":
			errors++
		case "skip":
			skipped++
		}
	}
	return tests, failures, errors, skipped
}

func writeCase(b *bytes.Buffer, pkgName string, c cas) {
	class := escape(pkgName)
	name := escape(c.name)
	time := seconds(c.elapsed)
	if c.status == "pass" {
		fmt.Fprintf(b, "    <testcase classname=\"%s\" name=\"%s\" time=\"%s\"/>\n", class, name, time)
		return
	}
	fmt.Fprintf(b, "    <testcase classname=\"%s\" name=\"%s\" time=\"%s\">\n", class, name, time)
	msg := firstLine(c.output)
	switch c.status {
	case "flaky":
		if msg == "" {
			msg = "failed"
		}
		fmt.Fprintf(b, "      <flakyFailure message=\"%s\" type=\"failure\">", escape(msg))
		b.WriteString(escape(c.output))
		b.WriteString("</flakyFailure>\n")
	case "skip":
		if msg == "" {
			b.WriteString("      <skipped>")
		} else {
			fmt.Fprintf(b, "      <skipped message=\"%s\">", escape(msg))
		}
		b.WriteString(escape(c.output))
		b.WriteString("</skipped>\n")
	case "error":
		if msg == "" {
			msg = "error"
		}
		fmt.Fprintf(b, "      <error message=\"%s\" type=\"error\">", escape(msg))
		b.WriteString(escape(c.output))
		b.WriteString("</error>\n")
	default:
		if msg == "" {
			msg = "failed"
		}
		kind := "failure"
		if c.build {
			kind = "build"
		}
		fmt.Fprintf(b, "      <failure message=\"%s\" type=\"%s\">", escape(msg), kind)
		b.WriteString(escape(c.output))
		b.WriteString("</failure>\n")
	}
	b.WriteString("    </testcase>\n")
}
