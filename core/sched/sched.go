// Package sched runs the steps of a valid gate: at most Jobs at once, within a CPU and memory budget, a step only after its needs passed, never two holders of a lock together.
package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/core/resource"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

// Options says how many steps may run at once and what a failure does. A non-nil Rank picks which ready step starts first,
// a higher rank before a lower one and equal ranks in plan order; it never makes a step ready, skips one or changes what runs.
type Options struct {
	Jobs     int
	Serial   bool
	FailFast bool
	Budget   Budget
	Rank     func(port.Step) int
}

// Budget limits what the running steps may cost together: CPUs cores and MemKiB of peak memory; zero means no limit.
// A step with no Estimate counts as 1 core and no memory; one larger than a limit starts only when nothing else runs.
type Budget struct {
	CPUs     float64
	MemKiB   int64
	Estimate func(id string) (resource.Estimate, bool)
}

func (b Budget) active() bool { return b.CPUs > 0 || b.MemKiB > 0 }

const bypassPerJob = 2

// Runner executes one step until it ends or ctx is cancelled.
type Runner func(ctx context.Context, s port.Step) port.Outcome

// Observer hears every step start and end, from one goroutine, in the order the scheduler decided them.
type Observer interface {
	Started(s port.Step)
	Finished(r schema.StepRun)
}

// Splitter plans a split step once its needs passed, returning the shards that run in its place, and
// checks the shards once they all ended; a check error fails the split step.
type Splitter interface {
	Expand(ctx context.Context, s port.Step) ([]port.Step, error)
	Check(ctx context.Context, s port.Step, shards []schema.StepRun) error
}

// Result is a finished run: its start, wall time, overall status, one record per step in gate order and the first failure.
type Result struct {
	Start        time.Time
	Wall         time.Duration
	Status       schema.Status
	Steps        []schema.StepRun
	FirstFailure *schema.Failure
}

// Scheduler runs gates with an injected runner and clock; with Split set, a step with a split is planned when it becomes ready.
type Scheduler struct {
	Run      Runner
	Now      port.Clock
	Observer Observer
	Split    Splitter
}

// PlanReason is the reason a split step fails with when it cannot be planned once ready, in either mode.
func PlanReason(err error) string { return fmt.Sprintf("plan: %v", err) }

// CheckSuffix names the record of a split step whose completeness check failed: test#check.
const CheckSuffix = "#check"

type jobKind int

const (
	jobStep jobKind = iota
	jobExpand
	jobCheck
)

type finished struct {
	id      string
	kind    jobKind
	outcome port.Outcome
	start   time.Time
	end     time.Time
	shards  []port.Step
	err     error
}

type group struct {
	shards   []string
	checking bool
	failure  *schema.StepRun
}

type state struct {
	order    []port.Step
	listing  []string
	position map[string]int
	records  []*schema.StepRun
	started  []bool
	groups   map[string]*group
	locks    map[string]bool
	running  int
	start    time.Time
	since    map[string]int
	tick     int
	bypass   map[string]int
	used     resource.Estimate
	cost     map[string]resource.Estimate
	rank     func(port.Step) int
	ranks    map[string]int
	first    *schema.Failure
}

// Execute runs every step of g; a failure skips its dependents, and with FailFast or a cancelled ctx it stops the rest.
func (s Scheduler) Execute(ctx context.Context, g port.Gate, opt Options) Result {
	order := g.Steps
	jobs := max(1, opt.Jobs)
	if opt.Serial {
		order = plan.Order(g)
		jobs = 1
	}
	st := &state{order: slices.Clone(order), records: make([]*schema.StepRun, len(order)), started: make([]bool, len(order)), groups: map[string]*group{}, locks: map[string]bool{}, start: s.Now(), since: map[string]int{}, bypass: map[string]int{}, cost: map[string]resource.Estimate{}, rank: opt.Rank, ranks: map[string]int{}}
	if opt.Serial {
		st.rank = nil
	}
	for _, step := range g.Steps {
		st.listing = append(st.listing, step.ID)
	}
	st.index()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan finished)
	stopping := false
	for {
		if ctx.Err() != nil {
			stopping = true
		}
		s.settle(st, stopping)
		s.checks(runCtx, st, done)
		if opt.Budget.active() {
			if !stopping {
				s.admit(runCtx, st, opt.Budget, jobs, done)
			}
		} else {
			s.startInOrder(runCtx, st, jobs, stopping, done)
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
			if failed := s.finish(st, f, stopping); failed && opt.FailFast && !stopping {
				stopping = true
				cancel()
			}
		case <-ctx.Done():
			stopping = true
		}
	}
	return s.result(st, ctx.Err() != nil)
}

func (s Scheduler) startInOrder(ctx context.Context, st *state, jobs int, stopping bool, done chan<- finished) {
	for _, i := range st.sequence() {
		if st.running >= jobs || stopping {
			return
		}
		step := st.order[i]
		if st.started[i] || st.records[i] != nil || !st.ready(step) || st.locked(step) {
			continue
		}
		st.started[i] = true
		st.hold(step, true)
		st.running++
		if step.Split != nil && s.Split != nil {
			go s.expand(ctx, step, done)
			continue
		}
		if s.Observer != nil {
			s.Observer.Started(step)
		}
		go s.launch(ctx, step, done)
	}
}

func (s Scheduler) admit(ctx context.Context, st *state, b Budget, jobs int, done chan<- finished) {
	var cands []int
	for i, step := range st.order {
		if st.started[i] || st.records[i] != nil || !st.ready(step) {
			continue
		}
		if _, ok := st.since[step.ID]; !ok {
			st.tick++
			st.since[step.ID] = st.tick
		}
		cands = append(cands, i)
	}
	st.sortByRank(cands)
	for _, i := range cands {
		step := st.order[i]
		if st.running >= jobs {
			return
		}
		if st.locked(step) {
			continue
		}
		expands := step.Split != nil && s.Split != nil
		need, ok := st.admission(step, b, expands)
		if !ok {
			continue
		}
		if head := st.waiting(cands, i, b, s.Split != nil); head != "" {
			if st.bypass[head] >= bypassPerJob*jobs {
				continue
			}
			st.bypass[head]++
		}
		st.started[i] = true
		st.hold(step, true)
		st.running++
		if expands {
			go s.expand(ctx, step, done)
			continue
		}
		if b.active() {
			st.cost[step.ID] = need
			st.used.CPUs += need.CPUs
			st.used.MemKiB += need.MemKiB
		}
		if s.Observer != nil {
			s.Observer.Started(step)
		}
		go s.launch(ctx, step, done)
	}
}

func (st *state) rankOf(step port.Step) int {
	if st.rank == nil {
		return 0
	}
	r, ok := st.ranks[step.ID]
	if !ok {
		r = st.rank(step)
		st.ranks[step.ID] = r
	}
	return r
}

func (st *state) sortByRank(idx []int) {
	if st.rank != nil {
		slices.SortStableFunc(idx, func(a, b int) int { return cmp.Compare(st.rankOf(st.order[b]), st.rankOf(st.order[a])) })
	}
}

func (st *state) sequence() []int {
	idx := make([]int, len(st.order))
	for i := range idx {
		idx[i] = i
	}
	st.sortByRank(idx)
	return idx
}

func (st *state) noteFailure(id string, status schema.Status, at time.Time) {
	if status != schema.StatusFailed && status != schema.StatusTimedOut {
		return
	}
	ms := at.Sub(st.start).Milliseconds()
	if st.first == nil || ms < st.first.AtMS {
		st.first = &schema.Failure{ID: id, AtMS: ms}
	}
}

func (st *state) waiting(cands []int, at int, b Budget, split bool) string {
	head, oldest := "", st.since[st.order[at].ID]
	for _, c := range cands {
		step := st.order[c]
		if st.started[c] || st.since[step.ID] >= oldest || st.locked(step) {
			continue
		}
		if _, ok := st.admission(step, b, step.Split != nil && split); !ok {
			head, oldest = step.ID, st.since[step.ID]
		}
	}
	return head
}

func (st *state) admission(step port.Step, b Budget, expands bool) (resource.Estimate, bool) {
	if !b.active() || expands {
		return resource.Estimate{}, true
	}
	est := resource.Estimate{CPUs: 1}
	if b.Estimate != nil {
		if e, ok := b.Estimate(step.ID); ok {
			est = e
		}
	}
	const slack = 1e-9
	if (b.CPUs > 0 && est.CPUs > b.CPUs+slack) || (b.MemKiB > 0 && est.MemKiB > b.MemKiB) {
		return est, st.running == 0
	}
	fitsCPU := b.CPUs <= 0 || st.used.CPUs+est.CPUs <= b.CPUs+slack
	fitsMem := b.MemKiB <= 0 || st.used.MemKiB+est.MemKiB <= b.MemKiB
	return est, fitsCPU && fitsMem
}

func (s Scheduler) finish(st *state, f finished, stopping bool) bool {
	i := st.position[f.id]
	step := st.order[i]
	if f.kind != jobCheck {
		st.hold(step, false)
	}
	if need, ok := st.cost[f.id]; ok && f.kind == jobStep {
		st.used.CPUs -= need.CPUs
		st.used.MemKiB -= need.MemKiB
		delete(st.cost, f.id)
	}
	switch f.kind {
	case jobExpand:
		if f.err == nil && len(f.shards) > 0 {
			st.splice(i, f.shards)
			return false
		}
		rec := base(step)
		rec.Status, rec.Reason = schema.StatusFailed, PlanReason(f.err)
		if f.err == nil {
			rec.Reason = "plan: the splitter returned no shard"
		}
		if stopping {
			rec.Status, rec.Reason, rec.Stopped = schema.StatusSkipped, "the run stopped before it started", true
		}
		st.records[i] = &rec
		s.observe(rec)
		st.noteFailure(rec.ID, rec.Status, f.end)
		return rec.Status != schema.StatusPassed && !stopping
	case jobCheck:
		rec := base(step)
		rec.Status = groupStatus(st, st.groups[f.id])
		if f.err != nil && rec.Status == schema.StatusPassed {
			rec.Status, rec.Reason = schema.StatusFailed, f.err.Error()
			fail := base(step)
			fail.ID, fail.Run, fail.Splitter = step.ID+CheckSuffix, []string{"shinsoku: completeness check of " + step.ID}, ""
			fail.Status, fail.Reason = schema.StatusFailed, "completeness check failed: "+f.err.Error()
			st.groups[f.id].failure = &fail
			s.observe(fail)
			st.noteFailure(fail.ID, fail.Status, f.end)
		}
		st.records[i] = &rec
		return f.err != nil
	default:
		rec := record(step, f, st.start)
		st.records[i] = &rec
		s.observe(rec)
		st.noteFailure(rec.ID, rec.Status, f.end)
		return rec.Status != schema.StatusPassed
	}
}

func groupStatus(st *state, g *group) schema.Status {
	if slices.ContainsFunc(g.shards, func(id string) bool { return st.records[st.position[id]].Status == schema.StatusTimedOut }) {
		return schema.StatusTimedOut
	}
	for _, id := range g.shards {
		if r := st.records[st.position[id]]; r.Status != schema.StatusPassed {
			if r.Status == schema.StatusSkipped {
				return schema.StatusSkipped
			}
			return schema.StatusFailed
		}
	}
	return schema.StatusPassed
}

func (s Scheduler) observe(rec schema.StepRun) {
	if s.Observer != nil {
		s.Observer.Finished(rec)
	}
}

func (s Scheduler) checks(ctx context.Context, st *state, done chan<- finished) {
	for id, g := range st.groups {
		if g.checking {
			continue
		}
		var shards []schema.StepRun
		for _, sid := range g.shards {
			if r := st.records[st.position[sid]]; r != nil {
				shards = append(shards, *r)
			}
		}
		if len(shards) < len(g.shards) {
			continue
		}
		g.checking = true
		step := st.order[st.position[id]]
		st.running++
		go func() {
			start := s.Now()
			err := s.Split.Check(ctx, step, shards)
			done <- finished{id: id, kind: jobCheck, err: err, start: start, end: s.Now()}
		}()
	}
}

func (s Scheduler) expand(ctx context.Context, step port.Step, done chan<- finished) {
	start := s.Now()
	shards, err := s.Split.Expand(ctx, step)
	done <- finished{id: step.ID, kind: jobExpand, shards: shards, err: err, start: start, end: s.Now()}
}

func (s Scheduler) launch(ctx context.Context, step port.Step, done chan<- finished) {
	start := s.Now()
	out := s.Run(ctx, step)
	done <- finished{id: step.ID, outcome: out, start: start, end: s.Now()}
}

func (st *state) index() {
	st.position = make(map[string]int, len(st.order))
	for i, step := range st.order {
		st.position[step.ID] = i
	}
}

func (st *state) splice(i int, shards []port.Step) {
	id := st.order[i].ID
	ids := make([]string, len(shards))
	for k, sh := range shards {
		ids[k] = sh.ID
	}
	st.order = slices.Concat(st.order[:i+1], shards, st.order[i+1:])
	st.records = slices.Concat(st.records[:i+1], make([]*schema.StepRun, len(shards)), st.records[i+1:])
	st.started = slices.Concat(st.started[:i+1], make([]bool, len(shards)), st.started[i+1:])
	at := slices.Index(st.listing, id)
	st.listing = slices.Concat(st.listing[:at+1], ids, st.listing[at+1:])
	st.groups[id] = &group{shards: ids}
	st.index()
}

func (s Scheduler) settle(st *state, stopping bool) {
	for changed := true; changed; {
		changed = false
		for i, step := range st.order {
			if st.started[i] || st.records[i] != nil {
				continue
			}
			reason, stopped := st.blocked(step)
			if reason == "" && stopping {
				reason, stopped = "the run stopped before it started", true
			}
			if reason == "" {
				continue
			}
			rec := base(step)
			rec.Status, rec.Reason, rec.Stopped = schema.StatusSkipped, reason, stopped
			st.records[i] = &rec
			s.observe(rec)
			changed = true
		}
	}
}

func (s Scheduler) result(st *state, interrupted bool) Result {
	end := s.Now()
	res := Result{Start: st.start, Wall: end.Sub(st.start), Status: schema.StatusPassed, FirstFailure: st.first}
	for _, r := range st.records {
		if r.Status != schema.StatusPassed {
			res.Status = schema.StatusFailed
		}
	}
	if interrupted {
		res.Status = schema.StatusCancelled
	}
	last := map[string]string{}
	for id, g := range st.groups {
		last[g.shards[len(g.shards)-1]] = id
	}
	for _, id := range st.listing {
		if _, expanded := st.groups[id]; expanded {
			continue
		}
		res.Steps = append(res.Steps, *st.records[st.position[id]])
		if g, ok := st.groups[last[id]]; ok && g.failure != nil {
			res.Steps = append(res.Steps, *g.failure)
		}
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

func (st *state) blocked(step port.Step) (string, bool) {
	for _, n := range step.Needs {
		r := st.records[st.position[n]]
		if r != nil && r.Status != schema.StatusPassed {
			return fmt.Sprintf("needs %s, which %s", n, verb(r.Status)), r.Stopped || r.Status == schema.StatusCancelled
		}
	}
	return "", false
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
	rec := schema.StepRun{ID: step.ID, Run: step.Run, Dir: step.Dir, Needs: step.Needs, Locks: step.Locks, ExitCode: schema.NoExit, Isolate: step.Isolate, SplitOf: step.SplitOf, Splitter: step.Splitter, EstimateMS: step.Estimate.Milliseconds()}
	if step.Split != nil {
		rec.SplitOf, rec.Splitter = step.ID, step.Split.By
	}
	return rec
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
