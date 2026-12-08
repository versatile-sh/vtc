package tui

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/schema"
)

const sample = `{"Action":"start","Package":"m/a"}
{"Action":"run","Package":"m/a","Test":"TestOne"}
{"Action":"output","Package":"m/a","Test":"TestOne","Output":"=== RUN   TestOne\n"}
{"Action":"pass","Package":"m/a","Test":"TestOne","Elapsed":0}
{"Action":"run","Package":"m/a","Test":"TestTwo"}
{"Action":"output","Package":"m/a","Test":"TestTwo","Output":"=== RUN   TestTwo\n"}
{"Action":"output","Package":"m/a","Test":"TestTwo","Output":"    a_test.go:9: boom\n"}
{"Action":"fail","Package":"m/a","Test":"TestTwo","Elapsed":0}
{"Action":"run","Package":"m/a","Test":"TestSkip"}
{"Action":"skip","Package":"m/a","Test":"TestSkip","Elapsed":0}
{"Action":"output","Package":"m/a","Output":"FAIL\n"}
{"Action":"fail","Package":"m/a","Elapsed":0}
{"Action":"output","Package":"m/b","Output":"? \tm/b\t[no test files]\n"}
{"Action":"skip","Package":"m/b","Elapsed":0}
{"Action":"build-output","ImportPath":"m/c [m/c.test]","Output":"c_test.go:3:1: undefined: x\n"}
{"Action":"output","Package":"m/c","Output":"FAIL\tm/c [build failed]\n"}
{"Action":"fail","Package":"m/c","Elapsed":0}
`

func TestStreamCountsAndFailures(t *testing.T) {
	t.Parallel()
	s := NewStream("shard")
	text, p := s.Feed([]byte(sample))
	if p.Passed != 1 || p.Failed != 1 || p.Skipped != 1 || p.PkgDone != 3 {
		t.Fatalf("counts %+v", p)
	}
	if len(p.Failures) != 2 {
		t.Fatalf("failures %+v", p.Failures)
	}
	if f := p.Failures[0]; f.Package != "m/a" || f.Test != "TestTwo" || !strings.Contains(f.Output, "a_test.go:9: boom") || f.ID != "shard" {
		t.Fatalf("test failure %+v", f)
	}
	if f := p.Failures[1]; f.Package != "m/c" || f.Test != "" || !strings.Contains(f.Output, "FAIL\tm/c [build failed]") {
		t.Fatalf("package failure %+v", f)
	}
	if !strings.Contains(string(text), "=== RUN   TestOne\n") || !s.Seen() {
		t.Fatalf("text %q", text)
	}
}

func TestStreamChunksAndLinesMatchWhole(t *testing.T) {
	t.Parallel()
	whole := NewStream("s")
	wt, wp := whole.Feed([]byte(sample))
	for _, size := range []int{1, 7, 64} {
		s := NewStream("s")
		var text bytes.Buffer
		var last Progress
		var fails []Failure
		for i := 0; i < len(sample); i += size {
			chunk, p := s.Feed([]byte(sample[i:min(i+size, len(sample))]))
			text.Write(chunk)
			last = p
			fails = append(fails, p.Failures...)
		}
		last.Failures = nil
		wp2 := wp
		wp2.Failures = nil
		if fmt.Sprint(last) != fmt.Sprint(wp2) || text.String() != string(wt) || fmt.Sprint(fails) != fmt.Sprint(wp.Failures) {
			t.Fatalf("size %d: %+v %q", size, last, text.String())
		}
	}
}

func TestStreamPassesThroughPlainTextAndSkipsHugeLines(t *testing.T) {
	t.Parallel()
	s := NewStream("s")
	text, _ := s.Feed([]byte("go: downloading x\n{not json\n"))
	if string(text) != "go: downloading x\n{not json\n" {
		t.Fatalf("text %q", text)
	}
	huge := bytes.Repeat([]byte("x"), maxStreamLine/4)
	for range 6 {
		s.Feed(huge)
	}
	if len(s.buf) > maxStreamLine {
		t.Fatalf("buffer %d", len(s.buf))
	}
	_, p := s.Feed([]byte("\n" + `{"Action":"pass","Package":"m/a","Test":"T"}` + "\n"))
	if p.Passed != 1 {
		t.Fatalf("a stream does not recover after a huge line: %+v", p)
	}
}

func TestStreamMemoryStaysBounded(t *testing.T) {
	t.Parallel()
	s := NewStream("s")
	var b strings.Builder
	for i := range maxCaptures * 3 {
		fmt.Fprintf(&b, `{"Action":"output","Package":"m/a","Test":"T%d","Output":"%s\n"}`+"\n", i, strings.Repeat("y", 3000))
	}
	s.Feed([]byte(b.String()))
	if len(s.tests) > maxCaptures {
		t.Fatalf("%d captures held", len(s.tests))
	}
	for k, v := range s.tests {
		if len(v) > maxCaptureSize {
			t.Fatalf("%s holds %d bytes", k, len(v))
		}
	}
}

func progressScenario() State {
	st := New(Options{Start: t0, Jobs: 2}, []Planned{{ID: "build", Est: 4 * time.Second}, {ID: "test", Split: true}})
	st = Update(st, Resized{Width: 80, Height: 24})
	st = Update(st, Expanded{ID: "test", Shards: []Shard{{ID: "test#1", Est: 10 * time.Second, Pkgs: 3}, {ID: "test#2", Est: 6 * time.Second, Pkgs: 2}}})
	return st
}

func TestETAFollowsThePlannedTimes(t *testing.T) {
	t.Parallel()
	st := progressScenario()
	eta, ok := st.eta()
	if !ok || eta != 10*time.Second {
		t.Fatalf("nothing started: %v %v", eta, ok)
	}
	st = Update(st, Started{ID: "build", At: t0})
	st = Update(st, Started{ID: "test#1", SplitOf: "test", At: t0})
	st = Update(st, Tick{Now: t0.Add(3 * time.Second)})
	if eta, _ := st.eta(); eta != 7*time.Second {
		t.Fatalf("after 3s: %v", eta)
	}
	st = Update(st, Finished{ID: "build", Status: schema.StatusPassed, Wall: 3 * time.Second})
	st = Update(st, Finished{ID: "test#1", SplitOf: "test", Status: schema.StatusPassed, Wall: 9 * time.Second})
	st = Update(st, Tick{Now: t0.Add(9 * time.Second)})
	if eta, _ := st.eta(); eta != 6*time.Second/2 && eta != 6*time.Second {
		t.Fatalf("one pending shard: %v", eta)
	}
	none := Update(New(Options{Start: t0}, []Planned{{ID: "lint"}}), Tick{Now: t0.Add(time.Second)})
	if _, ok := none.eta(); ok {
		t.Fatal("an eta without any planned time")
	}
	if strings.Contains(View(none, 80, 24)[0], "eta") {
		t.Fatal("the header shows an eta it cannot know")
	}
}

func TestProgressBarFollowsElapsedAgainstPlanned(t *testing.T) {
	t.Parallel()
	st := progressScenario()
	st = Update(st, Started{ID: "test#1", SplitOf: "test", At: t0})
	for _, c := range []struct {
		at   time.Duration
		want string
	}{{0, "[······]"}, {5 * time.Second, "[███···]"}, {10 * time.Second, "[██████]"}, {40 * time.Second, "[██████]"}} {
		st = Update(st, Tick{Now: t0.Add(c.at)})
		task := st.Task("test#1")
		if got := st.bar(task, st.status(task)); got != c.want {
			t.Fatalf("at %v: %q want %q", c.at, got, c.want)
		}
	}
	lint := New(Options{Start: t0}, []Planned{{ID: "lint"}})
	if got := lint.bar(lint.Task("lint"), StatusPending); strings.TrimSpace(got) != "" {
		t.Fatalf("a step with no planned time shows a bar: %q", got)
	}
}

func TestFailuresAreSelectableAndReadable(t *testing.T) {
	t.Parallel()
	st := progressScenario()
	st = press(st, Key{Code: KeyTab})
	if st.focus != FocusList || !strings.Contains(View(st, 80, 24)[23], "no failures yet") {
		t.Fatal("tab with no failure moved the focus or stayed silent")
	}
	st = Update(st, Progress{ID: "test#1", PkgDone: 1, Failed: 2, Failures: []Failure{
		{ID: "test#1", Package: "m/a", Test: "TestOne", Output: "=== RUN   TestOne\n    one failed\n"},
		{ID: "test#1", Package: "m/a", Test: "TestTwo", Output: "=== RUN   TestTwo\n    two failed\n"},
	}})
	st = press(st, Key{Code: KeyTab}, Key{Code: KeyDown})
	if st.focus != FocusFailures || st.failAt != 1 || !st.onFailure {
		t.Fatalf("focus %v at %d", st.focus, st.failAt)
	}
	frame := strings.Join(View(st, 80, 24), "\n")
	if !strings.Contains(frame, "> m/a TestTwo  two failed") || !strings.Contains(frame, "failure 2 of 2, from shard test#1") {
		t.Fatalf("the selected failure is not shown:\n%s", frame)
	}
	st = press(st, Key{Code: KeyUp}, Key{Code: KeyEnter})
	if st.focus != FocusLog || !strings.Contains(strings.Join(View(st, 80, 24), "\n"), "one failed") {
		t.Fatal("enter does not open the failure log")
	}
	st = press(st, Key{Code: KeyEsc})
	if st.focus != FocusFailures {
		t.Fatalf("esc from a failure log goes to %v", st.focus)
	}
	st = press(st, Key{Code: KeyTab}, Key{Code: KeyDown})
	if st.focus != FocusList || st.onFailure || st.Selected() == "" {
		t.Fatal("tab does not return to the shards")
	}
	if got := strings.Join(View(st, 80, 24), "\n"); strings.Contains(got, "failure 2 of 2") {
		t.Fatal("the log pane still shows the failure after returning to the shards")
	}
}

func TestFailuresAreCapped(t *testing.T) {
	t.Parallel()
	st := progressScenario()
	var many []Failure
	for i := range maxFailures + 50 {
		many = append(many, Failure{ID: "test#1", Package: "m/a", Test: fmt.Sprintf("T%d", i), Output: "x\n"})
	}
	st = Update(st, Progress{ID: "test#1", Failed: len(many), Failures: many})
	if len(st.failures) != maxFailures || st.failTotal != maxFailures+50 {
		t.Fatalf("%d kept of %d", len(st.failures), st.failTotal)
	}
	if !strings.Contains(View(st, 80, 24)[1+1+len(st.rows())], "failures 250 (200 shown)") {
		t.Fatal("the pane does not say it hides failures")
	}
}

func TestSummaryNamesTheSlowestShardAndTheSpread(t *testing.T) {
	t.Parallel()
	st := progressScenario()
	st = Update(st, Progress{ID: "test#1", PkgDone: 3, Passed: 30, Skipped: 1})
	st = Update(st, Progress{ID: "test#2", PkgDone: 2, Passed: 20, Failed: 1})
	st = Update(st, Finished{ID: "test#1", SplitOf: "test", Status: schema.StatusPassed, Wall: 12 * time.Second})
	st = Update(st, Finished{ID: "test#2", SplitOf: "test", Status: schema.StatusFailed, Wall: 8 * time.Second})
	st = Update(st, Ended{Status: schema.StatusFailed, Wall: 13 * time.Second, CPU: 40 * time.Second, PeakRSSKiB: 3 << 19})
	got := strings.Join(Summary(st), "\n")
	for _, want := range []string{"wall 13.0s  cpu 40.0s  peak rss 1.5 GiB", "slowest shard test#1 12.0s", "balance spread 4.0s, slowest over fastest 1.50x across 2 shards", "tests 50 passed, 1 failed, 1 skipped  packages 5/5"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if !strings.Contains(strings.Join(View(st, 80, 24), "\n"), "slowest shard test#1 12.0s") {
		t.Fatal("the final screen has no summary")
	}
	lone := Update(New(Options{Start: t0}, []Planned{{ID: "lint"}}), Ended{Status: schema.StatusPassed, Wall: time.Second})
	if s := Summary(lone); len(s) != 3 || !strings.HasPrefix(s[1], "no shard ran") {
		t.Fatalf("summary of a run with no shard: %q", s)
	}
}

func TestLayoutNeverOverflowsTheBody(t *testing.T) {
	t.Parallel()
	states := []State{progressScenario(), scenario(true), finished(scenario(true)), press(scenario(true), Key{Code: KeyTab})}
	for _, st := range states {
		for h := MinHeight; h <= 45; h++ {
			list, summary, failures, pane := st.layout(h - 2)
			if list+summary+failures+pane != h-2 || pane < 1 || list < 2 && h > 6 {
				t.Fatalf("height %d: list %d summary %d failures %d pane %d", h, list, summary, failures, pane)
			}
		}
	}
}
