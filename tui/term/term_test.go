package term

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/core/tui"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

var t0 = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

func TestDecoder(t *testing.T) {
	t.Parallel()
	var d Decoder
	got := d.Feed([]byte("jk\x1b[A\x1b[B\x1bOH\x1b[4~\x1b[5~\x1b[6~\r\x7f\x03é/"))
	want := []tui.Key{
		{Code: tui.KeyRune, Rune: 'j'}, {Code: tui.KeyRune, Rune: 'k'}, {Code: tui.KeyUp}, {Code: tui.KeyDown},
		{Code: tui.KeyHome}, {Code: tui.KeyEnd}, {Code: tui.KeyPageUp}, {Code: tui.KeyPageDown},
		{Code: tui.KeyEnter}, {Code: tui.KeyBackspace}, {Code: tui.KeyCtrlC}, {Code: tui.KeyRune, Rune: 'é'}, {Code: tui.KeyRune, Rune: '/'},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("keys\ngot  %v\nwant %v", got, want)
	}
	if k := d.Feed([]byte("\x1b")); len(k) != 1 || k[0].Code != tui.KeyEsc {
		t.Fatalf("a lone escape is %v", k)
	}
	if k := d.Feed([]byte("\x1b[")); len(k) != 0 {
		t.Fatalf("half a sequence decoded to %v", k)
	}
	if k := d.Feed([]byte("6~")); len(k) != 1 || k[0].Code != tui.KeyPageDown {
		t.Fatalf("a sequence split across reads is %v", k)
	}
	if k := d.Feed([]byte{0xc3}); len(k) != 0 {
		t.Fatal("half a rune decoded")
	}
	if k := d.Feed([]byte{0xa9}); len(k) != 1 || k[0].Rune != 'é' {
		t.Fatalf("a rune split across reads is %v", k)
	}
	if k := d.Feed([]byte("\x1b[99Zq")); len(k) != 1 || k[0].Rune != 'q' {
		t.Fatalf("an unknown sequence is not skipped: %v", k)
	}
}

func TestRendererDiffsLinesAndLimitsTheRate(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	r := NewRenderer(&out)
	if !r.Due(t0) {
		t.Fatal("the first frame is not due")
	}
	if err := r.Draw([]string{"aaa", "bbb", "ccc"}, t0); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != syncBegin+clearPaint+"\x1b[1;1Haaa\x1b[2;1Hbbb\x1b[3;1Hccc"+syncEnd {
		t.Fatalf("first frame %q", got)
	}
	frames := 0
	for ms := 1; ms <= 1000; ms++ {
		now := t0.Add(time.Duration(ms) * time.Millisecond)
		if r.Due(now) {
			frames++
			out.Reset()
			if err := r.Draw([]string{"aaa", fmt.Sprintf("b%02d", ms/50), "ccc"}, now); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); got != fmt.Sprintf("%s\x1b[2;1Hb%02d%s", syncBegin, ms/50, syncEnd) {
				t.Fatalf("frame at %dms wrote %q", ms, got)
			}
		}
	}
	if frames != MaxFrameRate {
		t.Fatalf("%d frames in a second, limit %d", frames, MaxFrameRate)
	}
	out.Reset()
	if err := r.Draw([]string{"aaa", "b20", "ccc"}, t0.Add(2*time.Second)); err != nil || out.Len() != 0 {
		t.Fatalf("an unchanged frame wrote %q", out.String())
	}
	r.Invalidate()
	if err := r.Draw([]string{"aaa", "b20", "ccc"}, t0.Add(3*time.Second)); err != nil || !strings.Contains(out.String(), clearPaint) {
		t.Fatalf("an invalidated frame did not repaint: %q", out.String())
	}
}

func TestChooseWithoutAnInteractiveInterfaceFallsBackToStream(t *testing.T) {
	t.Parallel()
	if Available {
		t.Skip("this platform has the interactive interface")
	}
	tty := Request{StdinTTY: true, StdoutTTY: true, Term: "xterm-256color"}
	if ui, notice, err := Choose(tty); err != nil || ui != UIStream || notice != "" {
		t.Fatalf("auto: %q %q %v", ui, notice, err)
	}
	tty.UI = UITUI
	if ui, notice, err := Choose(tty); err != nil || ui != UIStream || !strings.Contains(notice, "no interactive interface") {
		t.Fatalf("tui: %q %q %v", ui, notice, err)
	}
}

func TestChoose(t *testing.T) {
	t.Parallel()
	tty := Request{UI: "tui", StdinTTY: true, StdoutTTY: true, Term: "xterm-256color"}
	for _, c := range []struct {
		name   string
		req    Request
		ui     string
		notice string
	}{
		{"default on a terminal", Request{StdinTTY: true, StdoutTTY: true, Term: "xterm"}, UITUI, ""},
		{"auto on a terminal", Request{UI: "auto", StdinTTY: true, StdoutTTY: true, Term: "xterm"}, UITUI, ""},
		{"auto piped", Request{UI: "auto", StdinTTY: true, Term: "xterm"}, UIStream, ""},
		{"auto in CI", Request{StdinTTY: true, StdoutTTY: true, Term: "xterm", CI: true}, UIStream, ""},
		{"auto dumb", Request{StdinTTY: true, StdoutTTY: true, Term: "dumb"}, UIStream, ""},
		{"auto json", Request{StdinTTY: true, StdoutTTY: true, Term: "xterm", JSON: true}, UIStream, ""},
		{"default", Request{}, UIStream, ""},
		{"stream", Request{UI: "stream"}, UIStream, ""},
		{"tui", tty, UITUI, ""},
		{"stdout piped", Request{UI: "tui", StdinTTY: true, Term: "xterm"}, UIStream, "stdin and stdout"},
		{"stdin piped", Request{UI: "tui", StdoutTTY: true, Term: "xterm"}, UIStream, "stdin and stdout"},
		{"dumb", Request{UI: "tui", StdinTTY: true, StdoutTTY: true, Term: "dumb"}, UIStream, "dumb"},
		{"no TERM", Request{UI: "tui", StdinTTY: true, StdoutTTY: true}, UIStream, "TERM"},
		{"CI", Request{UI: "tui", StdinTTY: true, StdoutTTY: true, Term: "xterm", CI: true}, UIStream, "CI is set"},
		{"json", Request{UI: "tui", StdinTTY: true, StdoutTTY: true, Term: "xterm", JSON: true}, UIStream, "--json"},
	} {
		if !Available && c.ui == UITUI {
			continue
		}
		ui, notice, err := Choose(c.req)
		if err != nil || ui != c.ui || !strings.Contains(notice, c.notice) || (c.notice == "") != (notice == "") {
			t.Fatalf("%s: %q %q %v", c.name, ui, notice, err)
		}
		if notice != "" && strings.Count(notice, "\n") != 0 {
			t.Fatalf("%s: the notice is not one line", c.name)
		}
	}
	if _, _, err := Choose(Request{UI: "fancy"}); err == nil {
		t.Fatal("an unknown --ui value is accepted")
	}
	for _, c := range []struct {
		value         string
		noColor, tty  bool
		want, wantErr bool
	}{
		{"auto", false, true, true, false},
		{"", false, true, true, false},
		{"auto", true, true, false, false},
		{"auto", false, false, false, false},
		{"always", true, false, true, false},
		{"never", false, true, false, false},
		{"rainbow", false, true, false, true},
	} {
		got, err := Color(c.value, c.noColor, c.tty)
		if got != c.want || (err != nil) != c.wantErr {
			t.Fatalf("Color(%q, %v, %v) = %v, %v", c.value, c.noColor, c.tty, got, err)
		}
	}
}

func TestFollowerTailsAndDrains(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.log")
	f := NewFollower()
	defer f.Close()
	f.Add("a", path)
	if got := f.Poll(); len(got) != 0 {
		t.Fatalf("a missing log gave %v", got)
	}
	appendFile(t, path, "one\n")
	appendFile(t, path, "two\n")
	if got := f.Poll(); len(got) != 1 || string(got[0].Data) != "one\ntwo\n" {
		t.Fatalf("poll %q", got)
	}
	appendFile(t, path, "three\n")
	f.Finish("a", path)
	if got := f.Poll(); len(got) != 1 || string(got[0].Data) != "three\n" {
		t.Fatalf("drain %q", got)
	}
	if len(f.files) != 0 {
		t.Fatal("a drained log stays open")
	}
	big := filepath.Join(dir, "big.log")
	appendFile(t, big, strings.Repeat("x", skipBehind+readPerPoll+10))
	f.Finish("big", big)
	got := f.Poll()
	if len(got) != 1 || !strings.Contains(string(got[0].Data), "bytes skipped here") || len(got[0].Data) > readPerPoll+200 {
		t.Fatalf("a log far behind was not skipped: %d bytes", len(got[0].Data))
	}
	f.Finish("gone", filepath.Join(dir, "never.log"))
	f.Poll()
	if _, ok := f.files["gone"]; ok {
		t.Fatal("a finished task with no log is followed forever")
	}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

type fakeConsole struct {
	raw      atomic.Int32
	restored atomic.Int32
	w, h     int
}

func (c *fakeConsole) Raw() (func() error, error) {
	c.raw.Add(1)
	return func() error {
		c.restored.Add(1)
		return nil
	}, nil
}

func (c *fakeConsole) Size() (int, int, error) { return c.w, c.h, nil }

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type harness struct {
	p       *Program
	console *fakeConsole
	out     *syncBuffer
	keys    *io.PipeWriter
	tick    chan time.Time
	cancels chan struct{}
	done    chan error
	logDir  string
}

func newHarness(t *testing.T, hook func(tui.Event)) *harness {
	t.Helper()
	in, keys := io.Pipe()
	t.Cleanup(func() { _ = keys.Close() })
	var clock atomic.Int64
	h := &harness{console: &fakeConsole{w: 80, h: 24}, out: &syncBuffer{}, keys: keys, tick: make(chan time.Time), cancels: make(chan struct{}, 4), done: make(chan error, 1), logDir: t.TempDir()}
	h.p = New(Config{
		In: in, Out: h.out, Console: h.console, Now: func() time.Time { return t0.Add(time.Duration(clock.Add(1)) * 100 * time.Millisecond) }, Tick: h.tick,
		Cancel: func() { h.cancels <- struct{}{} }, Steps: []tui.Planned{{ID: "lint"}, {ID: "test", Split: true}},
		LogPath: func(id string) string { return filepath.Join(h.logDir, id+".log") },
	})
	h.p.hook = hook
	return h
}

func (h *harness) start(ctx context.Context) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				h.done <- fmt.Errorf("panic: %v", r)
			}
		}()
		h.done <- h.p.Run(ctx)
	}()
}

func (h *harness) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-h.done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

func TestRunClosesOnAPassedRunAndRestores(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	h.start(t.Context())
	h.p.Started(port.Step{ID: "lint"})
	appendFile(t, filepath.Join(h.logDir, "lint.log"), "linting\n")
	h.tick <- t0.Add(time.Second)
	h.p.Finished(schema.StepRun{ID: "lint", Status: schema.StatusPassed, WallMS: 1000})
	h.p.Ended(schema.StatusPassed, time.Second, 0, 0)
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	if h.console.raw.Load() != 1 || h.console.restored.Load() != 1 {
		t.Fatalf("raw %d restored %d", h.console.raw.Load(), h.console.restored.Load())
	}
	out := h.out.String()
	if !strings.HasPrefix(out, enter) || !strings.HasSuffix(out, leave) {
		t.Fatalf("the alternate screen is not entered and left: %q ... %q", out[:min(40, len(out))], out[max(0, len(out)-40):])
	}
	if !strings.Contains(out, "lint") {
		t.Fatal("the task was never drawn")
	}
}

func TestRunRestoresWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	h.start(ctx)
	cancel()
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	if h.console.restored.Load() != 1 || !strings.HasSuffix(h.out.String(), leave) {
		t.Fatal("an interrupt left the terminal raw")
	}
}

func TestRunRestoresOnPanic(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(ev tui.Event) {
		if _, ok := ev.(tui.Finished); ok {
			panic("boom")
		}
	})
	h.start(t.Context())
	h.p.Finished(schema.StepRun{ID: "lint", Status: schema.StatusFailed})
	err := h.wait(t)
	if err == nil || !strings.Contains(err.Error(), "panic: boom") {
		t.Fatalf("the panic did not propagate: %v", err)
	}
	if h.console.restored.Load() != 1 || !strings.HasSuffix(h.out.String(), leave) {
		t.Fatal("a panic left the terminal raw")
	}
}

func TestQuitWhileRunningCancelsAndWaitsForTheEnd(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	h.start(t.Context())
	h.p.Started(port.Step{ID: "lint"})
	if _, err := h.keys.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.cancels:
	case <-time.After(10 * time.Second):
		t.Fatal("q did not cancel the run")
	}
	select {
	case err := <-h.done:
		t.Fatalf("Run returned before the run ended: %v", err)
	default:
	}
	h.p.Finished(schema.StepRun{ID: "lint", Status: schema.StatusCancelled, Reason: "cancelled; process group killed"})
	h.p.Ended(schema.StatusCancelled, time.Second, 0, 0)
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	if len(h.cancels) != 0 {
		t.Fatal("the run was cancelled twice")
	}
}

func TestFailedRunStaysOpenUntilQ(t *testing.T) {
	t.Parallel()
	ended := make(chan struct{}, 1)
	h := newHarness(t, func(ev tui.Event) {
		if _, ok := ev.(tui.Ended); ok {
			ended <- struct{}{}
		}
	})
	h.start(t.Context())
	h.p.Started(port.Step{ID: "lint"})
	h.p.Finished(schema.StepRun{ID: "lint", Status: schema.StatusFailed, Reason: "exit 1"})
	h.p.Ended(schema.StatusFailed, time.Second, 0, 0)
	<-ended
	h.tick <- t0.Add(time.Second)
	select {
	case err := <-h.done:
		t.Fatalf("a failed run closed the view: %v", err)
	default:
	}
	if _, err := h.keys.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	if err := h.wait(t); err != nil {
		t.Fatal(err)
	}
	if len(h.cancels) != 0 {
		t.Fatal("q after the end cancelled")
	}
	if !strings.Contains(h.out.String(), "q quits and prints the summary") {
		t.Fatal("the final state was never drawn")
	}
}

func TestSplitterAndNotes(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	s := h.p.Splitter(fakeSplitter{})
	shards, err := s.Expand(t.Context(), port.Step{ID: "test"})
	if err != nil || len(shards) != 2 {
		t.Fatal(shards, err)
	}
	if _, err := s.Expand(t.Context(), port.Step{ID: "bad"}); err == nil {
		t.Fatal("the wrapped error is lost")
	}
	if err := s.Check(t.Context(), port.Step{ID: "test"}, nil); err == nil {
		t.Fatal("check is not forwarded")
	}
	fmt.Fprintf(h.p, "split    test  2 shards by gotest\npartial")
	evs := h.p.drain()
	if fmt.Sprint(evs) != fmt.Sprint([]tui.Event{tui.Expanded{ID: "test", Shards: []tui.Shard{{ID: "test.1", Est: time.Second}, {ID: "test.2"}}}, tui.Note{Text: "split    test  2 shards by gotest"}}) {
		t.Fatalf("events %v", evs)
	}
	var replay bytes.Buffer
	if err := h.p.Replay(&replay); err != nil || replay.String() != "split    test  2 shards by gotest\npartial" {
		t.Fatalf("replay %q", replay.String())
	}
}

type fakeSplitter struct{}

func (fakeSplitter) Expand(_ context.Context, s port.Step) ([]port.Step, error) {
	if s.ID == "bad" {
		return nil, errors.New("plan failed")
	}
	return []port.Step{{ID: s.ID + ".1", SplitOf: s.ID, Estimate: time.Second}, {ID: s.ID + ".2", SplitOf: s.ID}}, nil
}

func (fakeSplitter) Check(context.Context, port.Step, []schema.StepRun) error {
	return errors.New("checked")
}
