package sched_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/core/sched"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

type event struct {
	kind   string
	id     string
	status schema.Status
}

type recorder struct {
	mu     sync.Mutex
	events []event
	feed   chan event
}

func (r *recorder) Started(s port.Step) { r.add(event{kind: "start", id: s.ID}) }

func (r *recorder) Finished(s schema.StepRun) {
	r.add(event{kind: "end", id: s.ID, status: s.Status})
}

func (r *recorder) add(e event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
	if r.feed != nil {
		r.feed <- e
	}
}

func clock() port.Clock {
	var n atomic.Int64
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return func() time.Time { return base.Add(time.Duration(n.Add(1)) * time.Second) }
}

func outcomes(results map[string]port.Outcome) sched.Runner {
	return func(ctx context.Context, s port.Step) port.Outcome {
		if out, ok := results[s.ID]; ok {
			return out
		}
		return port.Outcome{Status: schema.StatusPassed}
	}
}

func step(id string, needs ...string) port.Step {
	return port.Step{ID: id, Run: []string{"cmd " + id}, Needs: needs}
}

func statuses(res sched.Result) map[string]schema.Status {
	m := map[string]schema.Status{}
	for _, s := range res.Steps {
		m[s.ID] = s.Status
	}
	return m
}

func failed(code int) port.Outcome {
	return port.Outcome{Status: schema.StatusFailed, ExitCode: code}
}

func TestFailedNeedSkipsDependentsAndKeepsGoing(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("tools"), step("lint", "tools"), step("report", "lint"), step("docs")}}
	s := sched.Scheduler{Now: clock(), Run: outcomes(map[string]port.Outcome{"tools": failed(2)})}
	res := s.Execute(t.Context(), g, sched.Options{Jobs: 4})
	want := map[string]schema.Status{"tools": schema.StatusFailed, "lint": schema.StatusSkipped, "report": schema.StatusSkipped, "docs": schema.StatusPassed}
	got := statuses(res)
	for id, st := range want {
		if got[id] != st {
			t.Errorf("%s: %s, want %s", id, got[id], st)
		}
	}
	if res.Status != schema.StatusFailed {
		t.Errorf("run status %s", res.Status)
	}
	for _, r := range res.Steps {
		if r.ID == "lint" && r.Reason != "needs tools, which failed" {
			t.Errorf("lint reason %q", r.Reason)
		}
		if r.Status == schema.StatusSkipped && r.ExitCode != schema.NoExit {
			t.Errorf("%s skipped with exit %d", r.ID, r.ExitCode)
		}
	}
	if ids := idsOf(res); !slices.Equal(ids, []string{"tools", "lint", "report", "docs"}) {
		t.Errorf("records out of gate order: %v", ids)
	}
}

func idsOf(res sched.Result) []string {
	var out []string
	for _, s := range res.Steps {
		out = append(out, s.ID)
	}
	return out
}

func TestFailFastStopsRunningAndUnstartedSteps(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("slow"), step("bad"), step("later"), step("after", "slow")}}
	badDone := make(chan struct{})
	run := func(ctx context.Context, s port.Step) port.Outcome {
		switch s.ID {
		case "slow":
			<-ctx.Done()
			return port.Outcome{Status: schema.StatusCancelled, ExitCode: schema.NoExit}
		case "bad":
			defer close(badDone)
			return failed(1)
		}
		return port.Outcome{Status: schema.StatusPassed}
	}
	s := sched.Scheduler{Now: clock(), Run: run}
	res := s.Execute(t.Context(), g, sched.Options{Jobs: 2, FailFast: true})
	<-badDone
	got := statuses(res)
	want := map[string]schema.Status{"slow": schema.StatusCancelled, "bad": schema.StatusFailed, "later": schema.StatusSkipped, "after": schema.StatusSkipped}
	for id, st := range want {
		if got[id] != st {
			t.Errorf("%s: %s, want %s", id, got[id], st)
		}
	}
}

func TestKeepGoingRunsEveryIndependentStep(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b"), step("c")}}
	s := sched.Scheduler{Now: clock(), Run: outcomes(map[string]port.Outcome{"a": failed(1), "b": failed(3)})}
	got := statuses(s.Execute(t.Context(), g, sched.Options{Jobs: 1}))
	if got["a"] != schema.StatusFailed || got["b"] != schema.StatusFailed || got["c"] != schema.StatusPassed {
		t.Fatalf("statuses %v", got)
	}
}

func TestLocksNeverOverlap(t *testing.T) {
	var steps []port.Step
	for i := range 6 {
		s := step(fmt.Sprintf("s%d", i))
		if i%2 == 0 {
			s.Locks = []string{"gocache"}
		}
		if i == 3 {
			s.Locks = []string{"gocache", "db"}
		}
		steps = append(steps, s)
	}
	rec := &recorder{}
	s := sched.Scheduler{Now: clock(), Run: outcomes(nil), Observer: rec}
	res := s.Execute(t.Context(), port.Gate{Name: "check", Steps: steps}, sched.Options{Jobs: 6})
	if res.Status != schema.StatusPassed {
		t.Fatalf("run %s", res.Status)
	}
	locks := map[string][]string{}
	for _, st := range steps {
		locks[st.ID] = st.Locks
	}
	holder := map[string]string{}
	for _, e := range rec.events {
		for _, l := range locks[e.id] {
			switch e.kind {
			case "start":
				if h, busy := holder[l]; busy {
					t.Fatalf("%s started while %s held lock %s: %v", e.id, h, l, rec.events)
				}
				holder[l] = e.id
			case "end":
				delete(holder, l)
			}
		}
	}
}

func TestIndependentStepsRunTogether(t *testing.T) {
	release := make(chan struct{})
	run := func(ctx context.Context, s port.Step) port.Outcome {
		<-release
		return port.Outcome{Status: schema.StatusPassed}
	}
	rec := &recorder{feed: make(chan event, 16)}
	s := sched.Scheduler{Now: clock(), Run: run, Observer: rec}
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b"), step("c", "a")}}
	done := make(chan sched.Result)
	go func() { done <- s.Execute(t.Context(), g, sched.Options{Jobs: 4}) }()
	started := map[string]bool{}
	for len(started) < 2 {
		e := <-rec.feed
		if e.kind != "start" {
			t.Fatalf("unexpected %v before a and b both started", e)
		}
		started[e.id] = true
	}
	if !started["a"] || !started["b"] {
		t.Fatalf("started %v, want a and b together", started)
	}
	close(release)
	res := <-done
	if res.Status != schema.StatusPassed {
		t.Fatalf("run %s", res.Status)
	}
}

func TestJobsBoundConcurrency(t *testing.T) {
	var running, peak atomic.Int64
	var mu sync.Mutex
	run := func(ctx context.Context, s port.Step) port.Outcome {
		n := running.Add(1)
		mu.Lock()
		peak.Store(max(peak.Load(), n))
		mu.Unlock()
		running.Add(-1)
		return port.Outcome{Status: schema.StatusPassed}
	}
	var steps []port.Step
	for i := range 20 {
		steps = append(steps, step(fmt.Sprintf("s%d", i)))
	}
	s := sched.Scheduler{Now: clock(), Run: run}
	s.Execute(t.Context(), port.Gate{Name: "check", Steps: steps}, sched.Options{Jobs: 3})
	if peak.Load() > 3 {
		t.Fatalf("peak concurrency %d over 3 jobs", peak.Load())
	}
}

func TestSerialRunsOneAtATimeInFileOrder(t *testing.T) {
	rec := &recorder{}
	s := sched.Scheduler{Now: clock(), Run: outcomes(nil), Observer: rec}
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b", "d"), step("c"), step("d")}}
	s.Execute(t.Context(), g, sched.Options{Jobs: 8, Serial: true})
	var trace []string
	for _, e := range rec.events {
		trace = append(trace, e.kind+" "+e.id)
	}
	want := []string{"start a", "end a", "start c", "end c", "start d", "end d", "start b", "end b"}
	if !slices.Equal(trace, want) {
		t.Fatalf("trace %v, want %v", trace, want)
	}
}

func TestCancelledContextStopsTheRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	run := func(ctx context.Context, s port.Step) port.Outcome {
		if s.ID == "first" {
			cancel()
			<-ctx.Done()
			return port.Outcome{Status: schema.StatusCancelled, ExitCode: schema.NoExit}
		}
		return port.Outcome{Status: schema.StatusPassed}
	}
	s := sched.Scheduler{Now: clock(), Run: run}
	res := s.Execute(ctx, port.Gate{Name: "check", Steps: []port.Step{step("first"), step("second")}}, sched.Options{Jobs: 1})
	got := statuses(res)
	if res.Status != schema.StatusCancelled || got["first"] != schema.StatusCancelled || got["second"] != schema.StatusSkipped {
		t.Fatalf("run %s, steps %v", res.Status, got)
	}
}

func TestRecordsCarryTimesAndUsage(t *testing.T) {
	s := sched.Scheduler{Now: clock(), Run: outcomes(map[string]port.Outcome{"a": {Status: schema.StatusPassed, UserCPU: 1500 * time.Millisecond, SystemCPU: 250 * time.Millisecond, PeakRSSKiB: 2048}})}
	res := s.Execute(t.Context(), port.Gate{Name: "check", Steps: []port.Step{step("a")}}, sched.Options{Jobs: 1})
	r := res.Steps[0]
	if r.StartOffsetMS != 1000 || r.WallMS != 1000 || r.UserCPUMS != 1500 || r.SystemCPUMS != 250 || r.PeakRSSKiB != 2048 {
		t.Fatalf("record %+v", r)
	}
	if !slices.Equal(r.Run, []string{"cmd a"}) {
		t.Fatalf("run %v", r.Run)
	}
}

type splitter struct {
	mu    sync.Mutex
	ran   *[]string
	check error
}

func (s *splitter) Expand(_ context.Context, st port.Step) ([]port.Step, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*s.ran = append(*s.ran, "plan "+st.ID)
	return []port.Step{
		{ID: st.ID + "#01", Run: []string{"a"}, Needs: st.Needs, SplitOf: st.ID, Splitter: "fake"},
		{ID: st.ID + "#02", Run: []string{"b"}, Needs: st.Needs, SplitOf: st.ID, Splitter: "fake"},
	}, nil
}

func (s *splitter) Check(context.Context, port.Step, []schema.StepRun) error {
	return s.check
}

func TestSplitStepIsPlannedOnlyOnceItsNeedsPassedAndDependentsWaitForTheCheck(t *testing.T) {
	var mu sync.Mutex
	var ran []string
	run := func(_ context.Context, s port.Step) port.Outcome {
		mu.Lock()
		ran = append(ran, "run "+s.ID)
		mu.Unlock()
		return port.Outcome{Status: schema.StatusPassed}
	}
	split := step("test", "gen")
	split.Split = &port.Split{By: "fake", Shards: 2}
	sp := &splitter{ran: &ran}
	s := sched.Scheduler{Now: clock(), Run: run, Split: sp}
	res := s.Execute(t.Context(), port.Gate{Name: "check", Steps: []port.Step{step("gen"), split, step("after", "test")}}, sched.Options{Jobs: 4})
	if !slices.Equal(ran, []string{"run gen", "plan test", "run test#01", "run test#02", "run after"}) && !slices.Equal(ran, []string{"run gen", "plan test", "run test#02", "run test#01", "run after"}) {
		t.Fatalf("order %v: the split is planned after gen and after waits for its shards", ran)
	}
	var ids []string
	for _, r := range res.Steps {
		ids = append(ids, r.ID)
	}
	if res.Status != schema.StatusPassed || !slices.Equal(ids, []string{"gen", "test#01", "test#02", "after"}) {
		t.Fatalf("status %s steps %v", res.Status, ids)
	}

	ran = nil
	sp.check = fmt.Errorf("missing m/c")
	res = s.Execute(t.Context(), port.Gate{Name: "check", Steps: []port.Step{step("gen"), split, step("after", "test")}}, sched.Options{Jobs: 4})
	got := statuses(res)
	if res.Status != schema.StatusFailed || got["test#check"] != schema.StatusFailed || got["after"] != schema.StatusSkipped {
		t.Fatalf("a failed completeness check must fail the split: %s %v", res.Status, got)
	}
}

func TestSplitStepSkippedBeforePlanningKeepsItsSplitIdentity(t *testing.T) {
	split := step("test", "gen")
	split.Split = &port.Split{By: "fake", Shards: 2}
	var ran []string
	s := sched.Scheduler{Now: clock(), Run: outcomes(map[string]port.Outcome{"gen": failed(1)}), Split: &splitter{ran: &ran}}
	res := s.Execute(t.Context(), port.Gate{Name: "check", Steps: []port.Step{step("gen"), split}}, sched.Options{Jobs: 2})
	if r := res.Steps[1]; r.ID != "test" || r.Status != schema.StatusSkipped || r.SplitOf != "test" || r.Splitter != "fake" || r.Stopped || len(ran) != 0 {
		t.Fatalf("record %+v, planned %v", r, ran)
	}
}

func TestStepsSkippedByAStopAreMarked(t *testing.T) {
	s := sched.Scheduler{Now: clock(), Run: outcomes(map[string]port.Outcome{"a": failed(1)})}
	res := s.Execute(t.Context(), port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b"), step("c", "b")}}, sched.Options{Jobs: 1, FailFast: true})
	for _, r := range res.Steps[1:] {
		if r.Status != schema.StatusSkipped || !r.Stopped {
			t.Fatalf("record %+v must be marked stopped", r)
		}
	}
}

type cancelOn struct {
	id     string
	cancel context.CancelFunc
}

func (c cancelOn) Started(port.Step) {}

func (c cancelOn) Finished(r schema.StepRun) {
	if r.ID == c.id {
		c.cancel()
	}
}

func TestNoStepStartsAfterTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var started []string
	run := func(_ context.Context, s port.Step) port.Outcome {
		started = append(started, s.ID)
		return port.Outcome{Status: schema.StatusPassed}
	}
	s := sched.Scheduler{Now: clock(), Run: run, Observer: cancelOn{id: "first", cancel: cancel}}
	res := s.Execute(ctx, port.Gate{Name: "check", Steps: []port.Step{step("first"), step("second")}}, sched.Options{Jobs: 1})
	if slices.Contains(started, "second") || statuses(res)["second"] != schema.StatusSkipped {
		t.Fatalf("second started after the context was cancelled: started %v, steps %v", started, statuses(res))
	}
}
