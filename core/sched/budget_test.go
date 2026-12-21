package sched_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/core/resource"
	"github.com/versatile-sh/vtc/core/sched"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

type load struct {
	mu      sync.Mutex
	cur     resource.Estimate
	peak    resource.Estimate
	alone   map[string]bool
	running int
	maxRun  int
	overlap int
	reached chan struct{}
	order   []string
	costs   map[string]resource.Estimate
}

const overlapLimit = 30 * time.Second

func overlapping(n int, costs map[string]resource.Estimate) *load {
	return &load{costs: costs, overlap: n, reached: make(chan struct{})}
}

func (l *load) awaitOverlap() {
	if l.overlap == 0 {
		return
	}
	select {
	case <-l.reached:
	case <-time.After(overlapLimit):
	}
}

func (l *load) run(ctx context.Context, s port.Step) port.Outcome {
	l.mu.Lock()
	c := l.costs[s.ID]
	l.running++
	if l.running > l.maxRun {
		if l.maxRun = l.running; l.maxRun == l.overlap {
			close(l.reached)
		}
	}
	l.cur.CPUs += c.CPUs
	l.cur.MemKiB += c.MemKiB
	l.peak.CPUs = max(l.peak.CPUs, l.cur.CPUs)
	l.peak.MemKiB = max(l.peak.MemKiB, l.cur.MemKiB)
	if l.alone != nil && l.alone[s.ID] && l.running != 1 {
		l.alone[s.ID] = false
	}
	l.order = append(l.order, s.ID)
	l.mu.Unlock()
	l.awaitOverlap()
	time.Sleep(15 * time.Millisecond)
	l.mu.Lock()
	l.running--
	l.cur.CPUs -= c.CPUs
	l.cur.MemKiB -= c.MemKiB
	l.mu.Unlock()
	return port.Outcome{Status: schema.StatusPassed}
}

func (l *load) budget(cpus float64, mem int64) sched.Budget {
	return sched.Budget{CPUs: cpus, MemKiB: mem, Estimate: func(id string) (resource.Estimate, bool) {
		e, ok := l.costs[id]
		return e, ok
	}}
}

func TestBudgetKeepsPeakMemoryUnderLimit(t *testing.T) {
	l := overlapping(4, map[string]resource.Estimate{
		"heavy1": {CPUs: 1, MemKiB: 600}, "heavy2": {CPUs: 1, MemKiB: 600},
		"l1": {CPUs: 1, MemKiB: 50}, "l2": {CPUs: 1, MemKiB: 50}, "l3": {CPUs: 1, MemKiB: 50},
	})
	g := port.Gate{Name: "check", Steps: []port.Step{step("heavy1"), step("heavy2"), step("l1"), step("l2"), step("l3")}}
	s := sched.Scheduler{Now: clock(), Run: l.run}
	res := s.Execute(t.Context(), g, sched.Options{Jobs: 5, Budget: l.budget(0, 1000)})
	if res.Status != schema.StatusPassed {
		t.Fatalf("status %s", res.Status)
	}
	if l.peak.MemKiB > 1000 || l.peak.MemKiB < 700 {
		t.Fatalf("peak %d KiB: want under 1000 and a heavy task beside light ones", l.peak.MemKiB)
	}
}

func TestNoBudgetOverlapsEverything(t *testing.T) {
	l := overlapping(2, map[string]resource.Estimate{"a": {MemKiB: 600}, "b": {MemKiB: 600}})
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b")}}
	sched.Scheduler{Now: clock(), Run: l.run}.Execute(t.Context(), g, sched.Options{Jobs: 2})
	if l.peak.MemKiB != 1200 {
		t.Fatalf("peak %d, want both at once", l.peak.MemKiB)
	}
}

func TestBudgetCapsCPUs(t *testing.T) {
	l := overlapping(2, map[string]resource.Estimate{"a": {CPUs: 2}, "b": {CPUs: 2}, "c": {CPUs: 2}})
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b"), step("c")}}
	sched.Scheduler{Now: clock(), Run: l.run}.Execute(t.Context(), g, sched.Options{Jobs: 3, Budget: l.budget(4, 0)})
	if l.peak.CPUs != 4 {
		t.Fatalf("peak cpus %v, want 4", l.peak.CPUs)
	}
}

func TestOversizedStepRunsAloneAndUnknownCountsAsOneCore(t *testing.T) {
	l := overlapping(2, map[string]resource.Estimate{"big": {CPUs: 1, MemKiB: 5000}, "x": {MemKiB: 10}, "y": {MemKiB: 10}})
	l.alone = map[string]bool{"big": true}
	g := port.Gate{Name: "check", Steps: []port.Step{step("x"), step("unknown1"), step("unknown2"), step("big"), step("y")}}
	res := sched.Scheduler{Now: clock(), Run: l.run}.Execute(t.Context(), g, sched.Options{Jobs: 5, Budget: l.budget(2, 1000)})
	if res.Status != schema.StatusPassed {
		t.Fatalf("status %s", res.Status)
	}
	if !l.alone["big"] {
		t.Error("big ran beside another step")
	}
	if l.maxRun < 2 {
		t.Errorf("at most %d running: unknown steps cost 1 core each and fit a 2 core budget together", l.maxRun)
	}
}

func TestDefaultOptionsStartEverythingInGateOrder(t *testing.T) {
	var mu sync.Mutex
	var cur, peak int
	release := make(chan struct{})
	var once sync.Once
	run := func(ctx context.Context, s port.Step) port.Outcome {
		mu.Lock()
		cur++
		peak = max(peak, cur)
		if cur == 3 {
			once.Do(func() { close(release) })
		}
		mu.Unlock()
		<-release
		mu.Lock()
		cur--
		mu.Unlock()
		return port.Outcome{Status: schema.StatusPassed}
	}
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b"), step("c"), step("d", "a")}}
	rec := &recorder{}
	sched.Scheduler{Now: clock(), Run: run, Observer: rec}.Execute(t.Context(), g, sched.Options{Jobs: 3})
	var started []string
	for _, e := range rec.events {
		if e.kind == "start" {
			started = append(started, e.id)
		}
	}
	if peak != 3 || !slices.Equal(started, []string{"a", "b", "c", "d"}) {
		t.Fatalf("peak %d, start order %v: want a, b, c together, then d", peak, started)
	}
}

func TestBudgetHonoursJobsLimit(t *testing.T) {
	l := overlapping(2, map[string]resource.Estimate{"a": {}, "b": {}, "c": {}, "d": {}})
	g := port.Gate{Name: "check", Steps: []port.Step{step("a"), step("b"), step("c"), step("d")}}
	sched.Scheduler{Now: clock(), Run: l.run}.Execute(t.Context(), g, sched.Options{Jobs: 2, Budget: l.budget(100, 1<<20)})
	if l.maxRun != 2 {
		t.Fatalf("peak %d running, want the jobs limit 2", l.maxRun)
	}
}

func TestLargeStepIsNotStarvedByLightStream(t *testing.T) {
	costs := map[string]resource.Estimate{"big": {MemKiB: 900}}
	steps := []port.Step{step("first"), step("big")}
	costs["first"] = resource.Estimate{MemKiB: 300}
	for i := range 40 {
		id := string(rune('a'+i%26)) + string(rune('A'+i/26))
		costs[id] = resource.Estimate{MemKiB: 300}
		steps = append(steps, step(id))
	}
	l := &load{costs: costs}
	sched.Scheduler{Now: clock(), Run: l.run}.Execute(t.Context(), port.Gate{Name: "check", Steps: steps}, sched.Options{Jobs: 3, Budget: l.budget(0, 1000)})
	at := 0
	for i, id := range l.order {
		if id == "big" {
			at = i
		}
	}
	if at == 0 || at > 4*2*3 {
		t.Fatalf("big started as number %d of %d: starved", at, len(l.order))
	}
}

func startOrder(g port.Gate, opt sched.Options) []string {
	rec := &recorder{}
	sched.Scheduler{Now: clock(), Run: outcomes(nil), Observer: rec}.Execute(context.Background(), g, opt)
	var out []string
	for _, e := range rec.events {
		if e.kind == "start" {
			out = append(out, e.id)
		}
	}
	return out
}

func TestNoBudgetKeepsGateOrderWhenAStepBecomesReadyLate(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{step("x"), step("a", "x"), step("b"), step("c")}}
	if got := startOrder(g, sched.Options{Jobs: 1}); !slices.Equal(got, []string{"x", "a", "b", "c"}) {
		t.Fatalf("start order %v, want x a b c", got)
	}
}

func TestNoBudgetKeepsGateOrderWithLocks(t *testing.T) {
	lock := func(id string, needs ...string) port.Step {
		s := step(id, needs...)
		s.Locks = []string{"db"}
		return s
	}
	g := port.Gate{Name: "check", Steps: []port.Step{lock("x"), step("a", "x"), lock("b"), step("c"), lock("d", "x")}}
	if got := startOrder(g, sched.Options{Jobs: 1}); !slices.Equal(got, []string{"x", "a", "b", "c", "d"}) {
		t.Fatalf("start order %v", got)
	}
}

func TestStepAboveTheBudgetRunsAloneAndTheRunPasses(t *testing.T) {
	l := &load{costs: map[string]resource.Estimate{"known": {CPUs: 3}}}
	g := port.Gate{Name: "check", Steps: []port.Step{step("unknown"), step("known"), step("other")}}
	res := sched.Scheduler{Now: clock(), Run: l.run}.Execute(t.Context(), g, sched.Options{Jobs: 3, Budget: l.budget(0.5, 0)})
	if res.Status != schema.StatusPassed {
		t.Fatalf("status %s", res.Status)
	}
	if l.maxRun != 1 {
		t.Fatalf("%d ran together, want one at a time", l.maxRun)
	}
}

func TestABudgetThatNeverBindsStartsStepsInTheOrderOfNoBudget(t *testing.T) {
	lock := func(id string, needs ...string) port.Step {
		s := step(id, needs...)
		s.Locks = []string{"db"}
		return s
	}
	wide := sched.Budget{CPUs: 1000, MemKiB: 1 << 40, Estimate: func(string) (resource.Estimate, bool) {
		return resource.Estimate{CPUs: 1, MemKiB: 10}, true
	}}
	for name, g := range map[string]port.Gate{
		"a step ready late": {Name: "check", Steps: []port.Step{step("x"), step("a", "x"), step("b"), step("c")}},
		"locks":             {Name: "check", Steps: []port.Step{lock("x"), step("a", "x"), lock("b"), step("c"), lock("d", "x")}},
	} {
		t.Run(name, func(t *testing.T) {
			want := startOrder(g, sched.Options{Jobs: 1})
			if got := startOrder(g, sched.Options{Jobs: 1, Budget: wide}); !slices.Equal(got, want) {
				t.Fatalf("start order %v with a budget, %v without", got, want)
			}
		})
	}
}
