// Package sched runs the steps of a valid gate: at most Jobs at once, a step only after its needs passed, never two holders of a lock together.
package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/versatile-sh/gate-engine/core/plan"
	"github.com/versatile-sh/gate-engine/port"
	"github.com/versatile-sh/gate-engine/schema"
)

// Options says how many steps may run at once and what a failure does.
type Options struct {
	Jobs     int
	Serial   bool
	FailFast bool
}

// Runner executes one step until it ends or ctx is cancelled.
type Runner func(ctx context.Context, s port.Step) port.Outcome

// Observer hears every step start and end, from one goroutine, in the order the scheduler decided them.
type Observer interface {
	Started(s port.Step)
	Finished(r schema.StepRun)
}

// Result is a finished run: its start, wall time, overall status and one record per step in gate order.
type Result struct {
	Start  time.Time
	Wall   time.Duration
	Status schema.Status
	Steps  []schema.StepRun
}

// Scheduler runs gates with an injected runner and clock.
type Scheduler struct {
	Run      Runner
	Now      port.Clock
	Observer Observer
}

type finished struct {
	index   int
	outcome port.Outcome
	start   time.Time
	end     time.Time
}

type state struct {
	order    []port.Step
	position map[string]int
	records  []*schema.StepRun
	started  []bool
	locks    map[string]bool
	running  int
	start    time.Time
}

// Execute runs every step of g; a failure skips its dependents, and with FailFast or a cancelled ctx it stops the rest.
func (s Scheduler) Execute(ctx context.Context, g port.Gate, opt Options) Result {
	order := g.Steps
	jobs := max(1, opt.Jobs)
	if opt.Serial {
		order = plan.Order(g)
		jobs = 1
	}
	st := &state{order: order, position: make(map[string]int, len(order)), records: make([]*schema.StepRun, len(order)), started: make([]bool, len(order)), locks: map[string]bool{}, start: s.Now()}
	for i, step := range order {
		st.position[step.ID] = i
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan finished)
	stopping := false
	interrupted := ctx.Done()
	for {
		s.settle(st, stopping)
		for i, step := range st.order {
			if st.running >= jobs || stopping {
				break
			}
			if st.started[i] || st.records[i] != nil || !st.ready(step) || st.locked(step) {
				continue
			}
			st.started[i] = true
			st.hold(step, true)
			st.running++
			if s.Observer != nil {
				s.Observer.Started(step)
			}
			go s.launch(runCtx, i, step, done)
		}
		if st.running == 0 {
			if st.pending() == 0 {
				break
			}
			s.settle(st, true)
			continue
		}
		select {
		case f := <-done:
			st.running--
			step := st.order[f.index]
			st.hold(step, false)
			rec := record(step, f, st.start)
			st.records[f.index] = &rec
			if s.Observer != nil {
				s.Observer.Finished(rec)
			}
			if rec.Status != schema.StatusPassed && opt.FailFast && !stopping {
				stopping = true
				cancel()
			}
		case <-interrupted:
			interrupted = nil
			stopping = true
		}
	}
	return s.result(st, g, ctx.Err() != nil)
}

func (s Scheduler) launch(ctx context.Context, i int, step port.Step, done chan<- finished) {
	start := s.Now()
	out := s.Run(ctx, step)
	done <- finished{index: i, outcome: out, start: start, end: s.Now()}
}

func (s Scheduler) settle(st *state, stopping bool) {
	for changed := true; changed; {
		changed = false
		for i, step := range st.order {
			if st.started[i] || st.records[i] != nil {
				continue
			}
			reason := st.blocked(step)
			if reason == "" && stopping {
				reason = "the run stopped before it started"
			}
			if reason == "" {
				continue
			}
			rec := base(step)
			rec.Status, rec.Reason = schema.StatusSkipped, reason
			st.records[i] = &rec
			if s.Observer != nil {
				s.Observer.Finished(rec)
			}
			changed = true
		}
	}
}

func (s Scheduler) result(st *state, g port.Gate, interrupted bool) Result {
	end := s.Now()
	res := Result{Start: st.start, Wall: end.Sub(st.start), Status: schema.StatusPassed}
	byID := make(map[string]schema.StepRun, len(st.records))
	for _, r := range st.records {
		byID[r.ID] = *r
		if r.Status != schema.StatusPassed {
			res.Status = schema.StatusFailed
		}
	}
	if interrupted {
		res.Status = schema.StatusCancelled
	}
	for _, step := range g.Steps {
		res.Steps = append(res.Steps, byID[step.ID])
	}
	return res
}

func (st *state) ready(step port.Step) bool {
	for _, n := range step.Needs {
		r := st.records[st.position[n]]
		if r == nil || r.Status != schema.StatusPassed {
			return false
		}
	}
	return true
}

func (st *state) blocked(step port.Step) string {
	for _, n := range step.Needs {
		r := st.records[st.position[n]]
		if r != nil && r.Status != schema.StatusPassed {
			return fmt.Sprintf("needs %s, which %s", n, verb(r.Status))
		}
	}
	return ""
}

func (st *state) locked(step port.Step) bool {
	for _, l := range step.Locks {
		if st.locks[l] {
			return true
		}
	}
	return false
}

func (st *state) hold(step port.Step, on bool) {
	for _, l := range step.Locks {
		st.locks[l] = on
	}
}

func (st *state) pending() int {
	n := 0
	for i, r := range st.records {
		if r == nil && !st.started[i] {
			n++
		}
	}
	return n
}

func record(step port.Step, f finished, runStart time.Time) schema.StepRun {
	rec := base(step)
	rec.Status = f.outcome.Status
	rec.Reason = f.outcome.Reason
	rec.ExitCode = f.outcome.ExitCode
	rec.StartOffsetMS = f.start.Sub(runStart).Milliseconds()
	rec.WallMS = f.end.Sub(f.start).Milliseconds()
	rec.UserCPUMS = f.outcome.UserCPU.Milliseconds()
	rec.SystemCPUMS = f.outcome.SystemCPU.Milliseconds()
	rec.PeakRSSKiB = f.outcome.PeakRSSKiB
	return rec
}

func base(step port.Step) schema.StepRun {
	return schema.StepRun{ID: step.ID, Run: step.Run, Dir: step.Dir, Needs: step.Needs, Locks: step.Locks, ExitCode: schema.NoExit}
}

func verb(s schema.Status) string {
	switch s {
	case schema.StatusSkipped:
		return "was skipped"
	case schema.StatusTimedOut:
		return "timed out"
	case schema.StatusCancelled:
		return "was cancelled"
	default:
		return string(s)
	}
}
