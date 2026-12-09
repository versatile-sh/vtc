package tui

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/schema"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var t0 = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

const longName = "integration:a-very-long-task-name-that-never-fits-in-the-list"

func scenario(color bool) State {
	st := New(Options{Start: t0, Color: color, Jobs: 2}, []Planned{
		{ID: "lint", Est: 2 * time.Second}, {ID: "vet"}, {ID: "test", Split: true}, {ID: longName}, {ID: "docs:日本語"}, {ID: "cache-hit"}, {ID: "deploy"},
	})
	events := []Event{
		Resized{Width: 80, Height: 24},
		Started{ID: "lint", Log: ".shinsoku/runs/r1/steps/lint.log", At: t0},
		Started{ID: "vet", Log: ".shinsoku/runs/r1/steps/vet.log", At: t0},
		Expanded{ID: "test", Shards: []Shard{{ID: "test.1", Est: 10 * time.Second, Pkgs: 12}, {ID: "test.2", Est: 10 * time.Second, Pkgs: 10}, {ID: "test.3", Est: 8 * time.Second, Pkgs: 8}}},
		Started{ID: "test.1", SplitOf: "test", Log: ".shinsoku/runs/r1/steps/test.1.log", At: t0.Add(time.Second)},
		Started{ID: "test.2", SplitOf: "test", Log: ".shinsoku/runs/r1/steps/test.2.log", At: t0.Add(time.Second)},
		Started{ID: longName, Log: ".shinsoku/runs/r1/steps/long.log", At: t0.Add(2 * time.Second)},
		Started{ID: "docs:日本語", Log: ".shinsoku/runs/r1/steps/docs.log", At: t0.Add(2 * time.Second)},
		Progress{ID: "test.1", PkgDone: 12, Passed: 118, Skipped: 4},
		Progress{ID: "test.2", PkgDone: 4, Passed: 40, Failed: 2, Skipped: 1, Failures: []Failure{
			{ID: "test.2", Package: "example.com/app/store", Test: "TestSave", Output: "=== RUN   TestSave\n    store_test.go:41: want 3 rows, got 2\n--- FAIL: TestSave (0.01s)\n"},
			{ID: "test.2", Package: "example.com/app/store", Test: "TestLoad", Output: "=== RUN   TestLoad\n    store_test.go:77: \x1b[31mnil record\x1b[0m\n--- FAIL: TestLoad (0.00s)\n"},
		}},
		Output{ID: "lint", Data: []byte("\x1b[32mok\x1b[0m lint passed\n")},
		Output{ID: "vet", Data: []byte("checking 12 packages\nprogress 10%\rprogress 50%\rprogress 100%\n")},
		Output{ID: "vet", Data: []byte("\x1b[31m./app/app.go:12:2: unreachable code\x1b[0m\nwide 日本語テキスト output\n")},
		Finished{ID: "lint", Status: schema.StatusPassed, Wall: 1200 * time.Millisecond},
		Finished{ID: "vet", Status: schema.StatusFailed, Reason: "exit 1", Wall: 3400 * time.Millisecond},
		Finished{ID: "cache-hit", Status: StatusCached},
		Finished{ID: "deploy", Status: StatusUnaffected},
		Finished{ID: "test.1", SplitOf: "test", Status: schema.StatusPassed, Wall: 9 * time.Second},
		Tick{Now: t0.Add(12300 * time.Millisecond)},
		KeyPressed{Key{Code: KeyDown}},
		KeyPressed{Key{Code: KeyDown}},
		KeyPressed{Key{Code: KeyRight}},
		KeyPressed{Key{Code: KeyUp}},
	}
	for _, e := range events {
		st = Update(st, e)
	}
	return st
}

func finished(st State) State {
	for _, e := range []Event{
		Finished{ID: "test.2", SplitOf: "test", Status: schema.StatusPassed, Wall: 8 * time.Second},
		Finished{ID: "test.3", SplitOf: "test", Status: schema.StatusSkipped, Reason: "the run stopped before it started"},
		Finished{ID: longName, Status: schema.StatusTimedOut, Reason: "timed out after 10s", Wall: 10 * time.Second},
		Finished{ID: "docs:日本語", Status: schema.StatusPassed, Wall: 2 * time.Second},
		Ended{Status: schema.StatusFailed, Wall: 14 * time.Second},
	} {
		st = Update(st, e)
	}
	return st
}

func frame(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("|" + l + "|\n")
	}
	return b.String()
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s (run go test -update to create it): %v", path, err)
	}
	if got != string(want) {
		t.Fatalf("%s differs\ngot:\n%s\nwant:\n%s", name, got, want)
	}
}

func TestViewGolden(t *testing.T) {
	t.Parallel()
	running := scenario(false)
	done := finished(scenario(false))
	focused := Update(scenario(false), KeyPressed{Key{Code: KeyEnter}})
	for _, c := range []struct {
		name string
		st   State
		w, h int
	}{
		{"running-80x24", running, 80, 24},
		{"running-120x40", running, 120, 40},
		{"failure-80x24", press(running, Key{Code: KeyTab}, Key{Code: KeyDown}, Key{Code: KeyEnter}), 80, 24},
		{"failure-120x40", press(running, Key{Code: KeyTab}), 120, 40},
		{"running-40x10", running, 40, 10},
		{"running-log-40x10", focused, 40, 10},
		{"finished-80x24", done, 80, 24},
		{"finished-120x40", done, 120, 40},
		{"too-small-15x4", running, 15, 4},
		{"too-small-10x3", running, 10, 3},
		{"too-small-50x4", running, 50, 4},
	} {
		st := Update(c.st, Resized{Width: c.w, Height: c.h})
		golden(t, c.name, frame(View(st, c.w, c.h)))
	}
}

var onlySGR = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestViewLinesAreExactWidthWithOnlySGR(t *testing.T) {
	t.Parallel()
	for _, color := range []bool{false, true} {
		for _, st := range []State{scenario(color), finished(scenario(color)), Update(scenario(color), KeyPressed{Key{Code: KeyEnter}}), press(scenario(color), Key{Code: KeyTab}, Key{Code: KeyEnter}), press(scenario(color), Key{Code: KeyTab})} {
			for _, size := range [][2]int{{80, 24}, {120, 40}, {40, 10}, {59, 12}, {60, 12}, {20, 5}, {19, 5}, {1, 1}, {200, 3}, {100, 7}, {30, 30}} {
				lines := View(Update(st, Resized{Width: size[0], Height: size[1]}), size[0], size[1])
				if len(lines) != size[1] {
					t.Fatalf("%dx%d: %d lines", size[0], size[1], len(lines))
				}
				for i, l := range lines {
					if w := Width(l); w != size[0] {
						t.Fatalf("color %v %dx%d line %d is %d cells: %q", color, size[0], size[1], i, w, l)
					}
					if rest := onlySGR.ReplaceAllString(l, ""); strings.ContainsAny(rest, "\x1b\x07\r\n\u009b") {
						t.Fatalf("line %d holds a control character: %q", i, l)
					}
					if !color && strings.Contains(l, "\x1b") {
						t.Fatalf("colour off but line %d is styled: %q", i, l)
					}
				}
			}
		}
	}
}

func TestHostileOutputIsSanitised(t *testing.T) {
	t.Parallel()
	hostile := "before\x1b[2J\x1b[H\x1b[10;20Hmoved\x1b]0;pwned title\x07\x1b]52;c;cm0gLXJmIH4=\x07\x1b]52;c;cm0=\x1b\\" +
		"\x1bPq#0;2;0;0;0\x1b\\\x1b_apc\x1b\\\x1b[?1049l\x1b[?25h\x1b[6n\x1bc\x1b(0\xc2\x9b2J\x07\x08\x7f\u202eevil\u202c" +
		"\x1b[1;31mred\x1b[0m after\n"
	r := NewRing(10)
	if _, err := r.Write([]byte(hostile)); err != nil {
		t.Fatal(err)
	}
	got := r.Line(0)
	want := "beforemoved2Jevil\x1b[1;31mred\x1b[0m after"
	if got != want {
		t.Fatalf("sanitised line\ngot  %q\nwant %q", got, want)
	}
	st := New(Options{Start: t0, Color: true}, []Planned{{ID: "evil"}})
	st = Update(st, Started{ID: "evil", Log: "evil.log", At: t0})
	st = Update(st, Output{ID: "evil", Data: []byte(hostile)})
	st = Update(st, KeyPressed{Key{Code: KeyEnter}})
	for _, l := range View(st, 80, 24) {
		if rest := onlySGR.ReplaceAllString(l, ""); strings.ContainsAny(rest, "\x1b\x07\u009b") {
			t.Fatalf("hostile output reached the screen: %q", l)
		}
		if strings.Contains(l, "pwned") || strings.Contains(l, "cm0") {
			t.Fatalf("an OSC payload reached the screen: %q", l)
		}
	}
}

func TestOutputSplitAcrossWritesMatchesWhole(t *testing.T) {
	t.Parallel()
	text := []byte("a\x1b[31mé日\x1b]0;t\x07b\x1b[0m\r\nprogress 1\rprogress 2\n")
	whole := NewRing(10)
	_, _ = whole.Write(text)
	bytewise := NewRing(10)
	for i := range text {
		_, _ = bytewise.Write(text[i : i+1])
	}
	for i := range whole.Total() {
		if whole.Line(i) != bytewise.Line(i) {
			t.Fatalf("line %d: whole %q, byte by byte %q", i, whole.Line(i), bytewise.Line(i))
		}
	}
	if whole.Line(0) != "a\x1b[31mé日b\x1b[0m" || whole.Line(1) != "progress 2" {
		t.Fatalf("lines %q %q", whole.Line(0), whole.Line(1))
	}
}

func TestCarriageReturnReplacesTheLine(t *testing.T) {
	t.Parallel()
	r := NewRing(10)
	_, _ = r.Write([]byte("downloading 1%\rdownloading 50%\rdownloading 100%"))
	if r.Total() != 1 || r.Line(0) != "downloading 100%" {
		t.Fatalf("open line %q of %d", r.Line(0), r.Total())
	}
	_, _ = r.Write([]byte("\r\nnext\r\n"))
	if r.Line(0) != "downloading 100%" || r.Line(1) != "next" || r.Total() != 2 {
		t.Fatalf("lines %q %q total %d", r.Line(0), r.Line(1), r.Total())
	}
}

func TestInvalidUTF8KeepsTheFollowingText(t *testing.T) {
	t.Parallel()
	r := NewRing(10)
	_, _ = r.Write([]byte("a\xe2Zb\xffc\n"))
	if got := r.Line(0); got != "a�Zb�c" {
		t.Fatalf("line %q", got)
	}
}

func TestRingKeepsMemoryFlatOnA30MBLog(t *testing.T) {
	t.Parallel()
	r := NewRing(DefaultLines)
	line := bytes.Repeat([]byte("x"), 99)
	line = append(line, '\n')
	chunk := bytes.Repeat(line, 10000)
	for range 30 {
		_, _ = r.Write(chunk)
	}
	if r.Total() != 300000 || r.Dropped() != 300000-DefaultLines {
		t.Fatalf("total %d dropped %d", r.Total(), r.Dropped())
	}
	if r.Bytes() != DefaultLines*99 {
		t.Fatalf("kept %d bytes", r.Bytes())
	}
	if r.Line(r.Dropped()-1) != "" || r.Line(r.Total()-1) != string(line[:99]) {
		t.Fatal("ring boundaries wrong")
	}
	one := NewRing(DefaultLines)
	for range 30 {
		_, _ = one.Write(bytes.Repeat([]byte("y"), 1<<20))
	}
	if one.Bytes() > MaxLineBytes+len("…") || one.Total() != 1 {
		t.Fatalf("a 30 MB line kept %d bytes in %d lines", one.Bytes(), one.Total())
	}
}

func TestWidthAndFit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in   string
		w    int
		want string
	}{
		{"abc", 5, "abc  "},
		{"abcdef", 4, "abc…"},
		{"日本語", 5, "日本…"},
		{"日本語", 4, "日… "},
		{"\x1b[31mred\x1b[0m", 3, "\x1b[31mred\x1b[0m\x1b[0m"},
		{"éx", 2, "éx"},
		{"x", 0, ""},
	} {
		got := Fit(c.in, c.w)
		if got != c.want {
			t.Fatalf("Fit(%q, %d) = %q, want %q", c.in, c.w, got, c.want)
		}
		if c.w > 0 && Width(got) != c.w {
			t.Fatalf("Fit(%q, %d) is %d cells", c.in, c.w, Width(got))
		}
	}
	if RuneWidth('😀') != 2 || RuneWidth('a') != 1 || RuneWidth('́') != 0 || RuneWidth('한') != 2 {
		t.Fatal("rune widths")
	}
}

func press(st State, keys ...Key) State {
	for _, k := range keys {
		st = Update(st, KeyPressed{k})
	}
	return st
}

func runeKey(r rune) Key { return Key{Code: KeyRune, Rune: r} }

func ids(st State) []string {
	var out []string
	for _, r := range st.rows() {
		out = append(out, r.id)
	}
	return out
}

func TestFilterAndFailedOnly(t *testing.T) {
	t.Parallel()
	st := scenario(false)
	st = press(st, runeKey('/'), runeKey('T'), runeKey('E'), runeKey('s'))
	if got := fmt.Sprint(ids(st)); got != "[test test.1 test.2 test.3]" {
		t.Fatalf("filter tes: %s", got)
	}
	st = press(st, Key{Code: KeyBackspace}, Key{Code: KeyBackspace}, Key{Code: KeyBackspace}, runeKey('v'), runeKey('e'), runeKey('t'), Key{Code: KeyEnter})
	if got := fmt.Sprint(ids(st)); got != "[vet]" || st.Selected() != "vet" {
		t.Fatalf("filter vet: %s selected %s", got, st.Selected())
	}
	if !strings.Contains(View(st, 80, 24)[23], "[/vet]") {
		t.Fatal("the footer does not show the filter")
	}
	st = press(st, runeKey('/'), Key{Code: KeyEsc}, runeKey('e'))
	if got := fmt.Sprint(ids(st)); got != "[vet]" {
		t.Fatalf("failed only: %s", got)
	}
	st = finished(st)
	if got := fmt.Sprint(ids(st)); got != "[vet "+longName+"]" {
		t.Fatalf("failed only after the run: %s", got)
	}
	st = press(st, runeKey('e'), runeKey('/'), runeKey('z'), runeKey('z'), Key{Code: KeyEnter})
	if len(ids(st)) != 0 || !strings.Contains(View(st, 80, 24)[2], "no task matches") {
		t.Fatal("an empty filter result is not said")
	}
}

func TestSplitStepGroupsItsShards(t *testing.T) {
	t.Parallel()
	st := scenario(false)
	test := st.Task("test")
	if st.status(test) != StatusRunning {
		t.Fatalf("group status %s", st.status(test))
	}
	if d, n := st.progress(test); d != 1 || n != 3 {
		t.Fatalf("progress %d/%d", d, n)
	}
	st = finished(st)
	if st.status(st.Task("test")) != schema.StatusSkipped {
		t.Fatalf("a group with a skipped shard is %s", st.status(st.Task("test")))
	}
	st = Update(st, Finished{ID: "test#check", SplitOf: "test", Status: schema.StatusFailed, Reason: "completeness check failed"})
	if st.status(st.Task("test")) != schema.StatusFailed {
		t.Fatal("a failed completeness check does not fail the group")
	}
	if d, n := st.progress(st.Task("test")); d != 3 || n != 3 {
		t.Fatalf("the check row counts as a shard: %d/%d", d, n)
	}
	cached := New(Options{Start: t0}, []Planned{{ID: "t", Split: true}})
	cached = Update(cached, Expanded{ID: "t", Shards: []Shard{{ID: "t.1"}, {ID: "t.2"}}})
	cached = Update(cached, Finished{ID: "t.1", SplitOf: "t", Status: StatusCached})
	cached = Update(cached, Finished{ID: "t.2", SplitOf: "t", Status: StatusCached})
	if cached.status(cached.Task("t")) != StatusCached {
		t.Fatal("all-cached shards do not make a cached group")
	}
	planFail := Update(New(Options{Start: t0}, []Planned{{ID: "t", Split: true}}), Finished{ID: "t", SplitOf: "t", Status: schema.StatusFailed, Reason: "plan: boom"})
	if planFail.status(planFail.Task("t")) != schema.StatusFailed || len(planFail.order) != 1 {
		t.Fatal("a split step whose plan failed is not one failed row")
	}
}

func TestUnknownStatusRendersGenerically(t *testing.T) {
	t.Parallel()
	st := New(Options{Start: t0, Color: true}, []Planned{{ID: "x"}})
	st = Update(st, Finished{ID: "x", Status: "quarantined", Wall: time.Second})
	for _, l := range View(st, 80, 24) {
		if Width(l) != 80 {
			t.Fatal("width")
		}
	}
	if !strings.Contains(Strip(View(st, 80, 24)[2]), "quarantin") {
		t.Fatal("the unknown status is not shown")
	}
}

func TestCancelAndQuit(t *testing.T) {
	t.Parallel()
	st := scenario(false)
	st = press(st, runeKey('c'))
	if !strings.Contains(View(st, 80, 24)[23], "cancel the run?") {
		t.Fatal("no confirmation prompt")
	}
	st = press(st, runeKey('n'))
	if st.Cancel() {
		t.Fatal("n cancelled the run")
	}
	st = press(st, runeKey('c'), runeKey('y'))
	if !st.Cancel() || st.Quit() {
		t.Fatalf("c y: cancel %v quit %v", st.Cancel(), st.Quit())
	}
	st = Update(st, Ended{Status: schema.StatusCancelled})
	if st.Quit() {
		t.Fatal("a cancelled run closed the view without q")
	}
	if !press(st, runeKey('q')).Quit() {
		t.Fatal("q after the end does not quit")
	}
	running := press(scenario(false), Key{Code: KeyCtrlC})
	if !running.Cancel() || running.Quit() {
		t.Fatal("ctrl-c while running must cancel and wait for the end")
	}
	if !Update(running, Ended{Status: schema.StatusCancelled}).Quit() {
		t.Fatal("the view does not close once the cancelled run ended")
	}
	filtering := press(scenario(false), runeKey('/'), Key{Code: KeyCtrlC})
	if !filtering.Cancel() {
		t.Fatal("ctrl-c in the filter prompt does not cancel")
	}
	if !Update(scenario(false), Ended{Status: schema.StatusPassed}).Quit() {
		t.Fatal("a passed run keeps the view open")
	}
	if Update(scenario(false), Ended{Status: schema.StatusFailed}).Quit() {
		t.Fatal("a failed run closed the view")
	}
	if press(Update(scenario(false), Ended{Status: schema.StatusFailed}), runeKey('c')).Cancel() {
		t.Fatal("c after the end cancels")
	}
}

func TestLogPaneScrollAndFollow(t *testing.T) {
	t.Parallel()
	st := New(Options{Start: t0, Lines: 100}, []Planned{{ID: "a"}, {ID: "b"}})
	st = Update(st, Resized{Width: 80, Height: 24})
	st = Update(st, Started{ID: "a", Log: "a.log", At: t0})
	for i := range 150 {
		st = Update(st, Output{ID: "a", Data: fmt.Appendf(nil, "line %d\n", i)})
	}
	st = press(st, Key{Code: KeyEnter})
	body := func(st State) string {
		lines := View(st, 80, 24)
		for i, l := range lines {
			if strings.Contains(l, "full log: a.log") || strings.Contains(l, "earlier lines only") {
				return strings.TrimSpace(lines[i+1])
			}
		}
		return ""
	}
	if got := body(st); got != "line 133" {
		t.Fatalf("following, the first line is %q", got)
	}
	if !strings.Contains(strings.Join(View(st, 80, 24), "\n"), "50 earlier lines only in the full log: a.log") {
		t.Fatal("the pane does not say where the full log is")
	}
	st = press(st, Key{Code: KeyPageUp})
	if got := body(st); got != "line 117" {
		t.Fatalf("after page up %q", got)
	}
	st = Update(st, Output{ID: "a", Data: []byte("line 150\n")})
	if got := body(st); got != "line 117" {
		t.Fatalf("scrolled back, new output moved the pane: %q", got)
	}
	st = press(st, Key{Code: KeyHome})
	if got := body(st); got != "line 51" {
		t.Fatalf("home %q", got)
	}
	st = press(st, Key{Code: KeyUp})
	if got := body(st); got != "line 51" {
		t.Fatalf("up past the top %q", got)
	}
	st = press(st, Key{Code: KeyEnd})
	if got := body(st); got != "line 134" {
		t.Fatalf("end %q", got)
	}
	st = press(st, runeKey('f'), runeKey('k'), runeKey('f'))
	if got := body(st); got != "line 134" {
		t.Fatalf("f resumes following: %q", got)
	}
	st = press(st, runeKey('o'))
	if !strings.Contains(View(st, 80, 24)[23], "log a.log") {
		t.Fatal("o does not show the path")
	}
	st = press(st, Key{Code: KeyEsc}, Key{Code: KeyDown})
	if st.Selected() != "b" {
		t.Fatalf("esc then down selects %s", st.Selected())
	}
	help := press(st, runeKey('?'))
	if !strings.Contains(strings.Join(View(help, 80, 24), "\n"), "cancel the run, after y") {
		t.Fatal("? shows no key table")
	}
	if press(help, runeKey('x')).mode != modeNormal {
		t.Fatal("a key does not close the help")
	}
}

func TestSelectionStaysOnScreen(t *testing.T) {
	t.Parallel()
	var steps []Planned
	for i := range 30 {
		steps = append(steps, Planned{ID: fmt.Sprintf("step-%02d", i)})
	}
	st := New(Options{Start: t0}, steps)
	for range 25 {
		st = press(st, Key{Code: KeyDown})
	}
	found := false
	for _, l := range View(st, 80, 10) {
		found = found || strings.Contains(l, "> ") && strings.Contains(l, "step-25")
	}
	if !found {
		t.Fatalf("selected row not visible: %q", View(st, 80, 10))
	}
	st = press(st, Key{Code: KeyEnd})
	if st.Selected() != "step-29" {
		t.Fatal("end")
	}
}
