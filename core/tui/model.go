// Package tui is the pure model of the interactive run view: tasks and shards in plan order, their test counts, the failures, the log pane and the keys.
// State is owned by one goroutine: Update returns the next state and may reuse the output rings it holds.
package tui

import (
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/schema"
)

// The statuses the view shows besides those of schema: a task waiting, running, served from a cache or left out of the run.
const (
	StatusPending    schema.Status = "pending"
	StatusRunning    schema.Status = "running"
	StatusCached     schema.Status = "cached"
	StatusUnaffected schema.Status = "unaffected"
)

const checkSuffix = "#check"

// Focus is the pane that takes the arrow keys.
type Focus int

// The panes.
const (
	FocusList Focus = iota
	FocusLog
	FocusFailures
)

type mode int

const (
	modeNormal mode = iota
	modeFilter
	modeConfirm
	modeHelp
)

// Planned is one step of the run in plan order; Split marks a step that runs as shards and Est is its predicted time.
type Planned struct {
	ID    string
	Split bool
	Est   time.Duration
}

// Options configure a new state: the run start, colour, the lines kept per task, the run directory shown to the user and
// the number of steps that run at once, which the ETA divides the remaining planned time by.
type Options struct {
	Start   time.Time
	Color   bool
	Lines   int
	RunPath string
	Jobs    int
}

// Task is one row: a step, a shard, or a split step grouping its shards.
type Task struct {
	ID       string
	SplitOf  string
	Log      string
	Status   schema.Status
	Reason   string
	Start    time.Time
	Duration time.Duration
	Shards   []string
	Group    bool
	Out      *Ring
	Est      time.Duration
	Pkgs     int
	PkgDone  int
	Passed   int
	Failed   int
	Skipped  int
	started  bool
}

// State is everything the view shows; build it with New and change it only through Update.
type State struct {
	order      []string
	tasks      map[string]*Task
	expanded   map[string]bool
	selected   string
	focus      Focus
	mode       mode
	filter     string
	failedOnly bool
	follow     bool
	top        int
	start      time.Time
	now        time.Time
	width      int
	height     int
	color      bool
	lines      int
	runPath    string
	ended      bool
	runStatus  schema.Status
	wall       time.Duration
	message    string
	note       string
	cancel     bool
	quitting   bool
	jobs       int
	failures   []*failed
	failTotal  int
	failAt     int
	onFailure  bool
	cpu        time.Duration
	rssKiB     int64
}

type failed struct {
	Failure
	out *Ring
}

const maxFailures = 200

const failureLines = 64

// New returns the state of a run about to start with the given steps.
func New(opts Options, steps []Planned) State {
	st := State{tasks: map[string]*Task{}, expanded: map[string]bool{}, follow: true, start: opts.Start, now: opts.Start, color: opts.Color, lines: opts.Lines, runPath: opts.RunPath, jobs: max(1, opts.Jobs), width: 80, height: 24}
	if st.lines <= 0 {
		st.lines = DefaultLines
	}
	for _, s := range steps {
		t := st.task(s.ID, "")
		t.Group, t.Est = s.Split, s.Est
	}
	if len(st.order) > 0 {
		st.selected = st.order[0]
	}
	return st
}

// Event is something that changes the state.
type Event interface{ event() }

// Started says a step or shard began; Log is the path of its full log as shown to the user.
type Started struct {
	ID      string
	SplitOf string
	Log     string
	At      time.Time
}

// Shard is one planned shard of a split step: its predicted time and the packages it will run.
type Shard struct {
	ID   string
	Est  time.Duration
	Pkgs int
}

// Expanded says a split step was planned into these shards.
type Expanded struct {
	ID     string
	Shards []Shard
}

// Failure is a test or package that failed in a shard; Output is the first lines it printed.
type Failure struct {
	ID      string
	Package string
	Test    string
	Output  string
}

// Progress is the absolute test counts of a shard so far and the failures found since the last one.
type Progress struct {
	ID       string
	PkgDone  int
	Passed   int
	Failed   int
	Skipped  int
	Failures []Failure
}

// Output is a chunk of what a task wrote to its log.
type Output struct {
	ID   string
	Data []byte
}

// Finished says a task ended with a status, as the run record has it.
type Finished struct {
	ID      string
	SplitOf string
	Log     string
	Status  schema.Status
	Reason  string
	Wall    time.Duration
}

// Ended says the whole run ended; CPU and PeakRSSKiB are the totals of the run record.
type Ended struct {
	Status     schema.Status
	Wall       time.Duration
	CPU        time.Duration
	PeakRSSKiB int64
}

// Note is a line the run printed for the user, such as a split plan.
type Note struct{ Text string }

// KeyPressed is a key the user pressed.
type KeyPressed struct{ Key Key }

// Resized is the new terminal size.
type Resized struct{ Width, Height int }

// Tick moves the clock of the view.
type Tick struct{ Now time.Time }

func (Started) event()    {}
func (Expanded) event()   {}
func (Progress) event()   {}
func (Output) event()     {}
func (Finished) event()   {}
func (Ended) event()      {}
func (Note) event()       {}
func (KeyPressed) event() {}
func (Resized) event()    {}
func (Tick) event()       {}

// KeyCode names a key; KeyRune carries a printable rune.
type KeyCode int

// The keys the view understands.
const (
	KeyRune KeyCode = iota
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyPageUp
	KeyPageDown
	KeyHome
	KeyEnd
	KeyEnter
	KeyEsc
	KeyTab
	KeyBackspace
	KeyCtrlC
)

// Key is one key press.
type Key struct {
	Code KeyCode
	Rune rune
}

// Cancel reports whether the user asked to cancel the run.
func (st State) Cancel() bool { return st.cancel }

// Quit reports whether the view should close: the run ended and nothing is left to read, or the user quit.
func (st State) Quit() bool { return st.ended && (st.quitting || st.runStatus == schema.StatusPassed) }

// Ended reports whether the run ended.
func (st State) Ended() bool { return st.ended }

// Selected is the id of the selected row.
func (st State) Selected() string { return st.selected }

// Task returns the task with id, or nil.
func (st State) Task(id string) *Task { return st.tasks[id] }

func (st *State) task(id, splitOf string) *Task {
	if t, ok := st.tasks[id]; ok {
		return t
	}
	t := &Task{ID: id, SplitOf: splitOf, Status: StatusPending, Out: NewRing(st.lines)}
	st.tasks[id] = t
	if splitOf != "" && splitOf != id {
		parent := st.task(splitOf, "")
		parent.Group = true
		parent.Shards = append(parent.Shards, id)
		return t
	}
	t.SplitOf = ""
	st.order = append(st.order, id)
	return t
}

// Update returns the state after one event.
func Update(st State, ev Event) State {
	switch e := ev.(type) {
	case Started:
		t := st.task(e.ID, e.SplitOf)
		t.Status, t.Start, t.started = StatusRunning, e.At, true
		if e.Log != "" {
			t.Log = e.Log
		}
	case Expanded:
		for _, sh := range e.Shards {
			t := st.task(sh.ID, e.ID)
			t.Est, t.Pkgs = sh.Est, sh.Pkgs
		}
		st.expanded[e.ID] = true
	case Progress:
		st.progressOf(e)
	case Output:
		if t := st.tasks[e.ID]; t != nil {
			_, _ = t.Out.Write(e.Data)
		}
	case Finished:
		st.finish(e)
	case Ended:
		st.ended, st.runStatus, st.wall, st.cpu, st.rssKiB = true, e.Status, e.Wall, e.CPU, e.PeakRSSKiB
		if st.mode == modeConfirm {
			st.mode = modeNormal
		}
	case Note:
		st.note = strings.TrimSpace(e.Text)
	case KeyPressed:
		st.key(e.Key)
	case Resized:
		st.width, st.height = e.Width, e.Height
	case Tick:
		st.now = e.Now
	}
	st.clamp()
	return st
}

func (st *State) progressOf(e Progress) {
	t := st.tasks[e.ID]
	if t == nil {
		return
	}
	t.PkgDone, t.Passed, t.Failed, t.Skipped = e.PkgDone, e.Passed, e.Failed, e.Skipped
	for _, f := range e.Failures {
		st.failTotal++
		if len(st.failures) >= maxFailures {
			continue
		}
		out := NewRing(failureLines)
		_, _ = out.Write([]byte(f.Output))
		st.failures = append(st.failures, &failed{Failure: f, out: out})
	}
}

func (st *State) finish(e Finished) {
	splitOf := e.SplitOf
	if splitOf == e.ID {
		splitOf = ""
	}
	t := st.task(e.ID, splitOf)
	t.Status, t.Reason, t.Duration = e.Status, e.Reason, e.Wall
	if e.Log != "" {
		t.Log = e.Log
	}
}

func (st *State) key(k Key) {
	st.message = ""
	if k.Code == KeyCtrlC {
		st.mode = modeNormal
		st.quit()
		return
	}
	switch st.mode {
	case modeFilter:
		st.filterKey(k)
		return
	case modeConfirm:
		st.mode = modeNormal
		if k.Code == KeyRune && (k.Rune == 'y' || k.Rune == 'Y') {
			st.cancel = true
			st.message = "cancelling the run"
		}
		return
	case modeHelp:
		st.mode = modeNormal
		return
	}
	if k.Code == KeyRune && k.Rune == 'q' {
		st.quit()
		return
	}
	switch st.focus {
	case FocusLog:
		st.logKey(k)
	case FocusFailures:
		st.failKey(k)
	default:
		st.listKey(k)
	}
}

func (st *State) quit() {
	st.quitting = true
	if !st.ended {
		st.cancel = true
		st.message = "cancelling the run, then quitting"
	}
}

func (st *State) listKey(k Key) {
	rows := st.rows()
	at := indexOf(rows, st.selected)
	switch {
	case k.Code == KeyUp || k.Rune == 'k' && k.Code == KeyRune:
		st.selectAt(rows, at-1)
	case k.Code == KeyDown || k.Rune == 'j' && k.Code == KeyRune:
		st.selectAt(rows, at+1)
	case k.Code == KeyHome:
		st.selectAt(rows, 0)
	case k.Code == KeyEnd:
		st.selectAt(rows, len(rows)-1)
	case k.Code == KeyRight || k.Code == KeyRune && (k.Rune == 'l' || k.Rune == ' '):
		if t := st.tasks[st.selected]; t != nil && t.Group {
			st.expanded[t.ID] = k.Code == KeyRight || k.Rune == 'l' || !st.expanded[t.ID]
		}
	case k.Code == KeyLeft || k.Code == KeyRune && k.Rune == 'h':
		if t := st.tasks[st.selected]; t != nil {
			if t.SplitOf != "" {
				st.selected = t.SplitOf
			}
			st.expanded[st.selected] = false
		}
	case k.Code == KeyTab:
		st.focusFailures()
	case k.Code == KeyEnter:
		st.focus, st.follow = FocusLog, true
	case k.Code == KeyRune:
		st.command(k.Rune)
	}
}

func (st *State) focusFailures() {
	if len(st.failures) == 0 {
		st.message = "no failures yet"
		return
	}
	st.focus, st.onFailure, st.follow, st.top = FocusFailures, true, false, 0
}

func (st *State) failKey(k Key) {
	switch {
	case k.Code == KeyUp || k.Code == KeyRune && k.Rune == 'k':
		st.pickFailure(st.failAt - 1)
	case k.Code == KeyDown || k.Code == KeyRune && k.Rune == 'j':
		st.pickFailure(st.failAt + 1)
	case k.Code == KeyHome:
		st.pickFailure(0)
	case k.Code == KeyEnd:
		st.pickFailure(len(st.failures) - 1)
	case k.Code == KeyTab || k.Code == KeyEsc:
		st.focus, st.onFailure, st.follow, st.top = FocusList, false, true, 0
	case k.Code == KeyEnter:
		st.focus = FocusLog
	case k.Code == KeyRune:
		st.command(k.Rune)
	}
}

func (st *State) pickFailure(i int) {
	if len(st.failures) == 0 {
		return
	}
	i = min(max(i, 0), len(st.failures)-1)
	if i != st.failAt {
		st.failAt, st.top = i, 0
	}
}

func (st *State) command(r rune) {
	switch r {
	case '/':
		st.mode = modeFilter
	case 'e':
		st.failedOnly = !st.failedOnly
	case 'o':
		if t := st.tasks[st.selected]; t != nil && t.Log != "" {
			st.message = "log " + t.Log
		} else {
			st.message = "no log for this row"
		}
	case 'c':
		if !st.ended && !st.cancel {
			st.mode = modeConfirm
		}
	case '?':
		st.mode = modeHelp
	}
}

func (st *State) logKey(k Key) {
	page := max(1, st.logLines()-1)
	switch {
	case k.Code == KeyEsc:
		st.focus = FocusList
		if st.onFailure {
			st.focus = FocusFailures
		}
	case k.Code == KeyUp || k.Code == KeyRune && k.Rune == 'k':
		st.scroll(-1)
	case k.Code == KeyDown || k.Code == KeyRune && k.Rune == 'j':
		st.scroll(1)
	case k.Code == KeyPageUp:
		st.scroll(-page)
	case k.Code == KeyPageDown:
		st.scroll(page)
	case k.Code == KeyHome:
		st.follow, st.top = false, 0
	case k.Code == KeyEnd:
		st.follow = true
	case k.Code == KeyRune && k.Rune == 'f':
		st.follow = !st.follow
		if !st.follow {
			st.top = st.tailTop()
		}
	case k.Code == KeyRune && k.Rune == 'o':
		st.command('o')
	case k.Code == KeyRune && k.Rune == '?':
		st.mode = modeHelp
	case k.Code == KeyRune && k.Rune == 'c':
		st.command('c')
	}
}

func (st *State) filterKey(k Key) {
	switch k.Code {
	case KeyEnter:
		st.mode = modeNormal
	case KeyEsc:
		st.mode, st.filter = modeNormal, ""
	case KeyBackspace:
		if r := []rune(st.filter); len(r) > 0 {
			st.filter = string(r[:len(r)-1])
		}
	case KeyRune:
		st.filter += string(k.Rune)
	}
}

func (st *State) scroll(n int) {
	if st.follow {
		st.top = st.tailTop()
	}
	st.follow = false
	st.top += n
	if st.top >= st.tailTop() {
		st.top, st.follow = st.tailTop(), true
	}
}

func (st *State) selectAt(rows []row, i int) {
	if len(rows) == 0 {
		return
	}
	i = min(max(i, 0), len(rows)-1)
	if rows[i].id != st.selected || st.onFailure {
		st.selected, st.follow, st.top, st.onFailure = rows[i].id, true, 0, false
	}
}

func (st *State) clamp() {
	rows := st.rows()
	if len(rows) > 0 && indexOf(rows, st.selected) < 0 {
		st.selected = rows[0].id
	}
	if st.failAt >= len(st.failures) {
		st.failAt = max(0, len(st.failures)-1)
	}
	if st.onFailure {
		st.top = min(max(st.top, 0), st.tailTop())
		return
	}
	if t := st.tasks[st.selected]; t != nil && !st.follow {
		st.top = min(max(st.top, t.Out.Dropped()), st.tailTop())
	}
}

func (st *State) tailTop() int {
	if st.onFailure {
		if st.failAt >= len(st.failures) {
			return 0
		}
		return max(0, st.failures[st.failAt].out.Total()-st.logLines())
	}
	t := st.tasks[st.selected]
	if t == nil {
		return 0
	}
	return max(t.Out.Dropped(), t.Out.Total()-st.logLines())
}

type row struct {
	id    string
	depth int
}

func indexOf(rows []row, id string) int {
	for i, r := range rows {
		if r.id == id {
			return i
		}
	}
	return -1
}

func (st *State) rows() []row {
	var out []row
	for _, id := range st.order {
		t := st.tasks[id]
		var shards []row
		for _, sid := range t.Shards {
			if st.visible(st.tasks[sid], id) {
				shards = append(shards, row{id: sid, depth: 1})
			}
		}
		if !st.visible(t, "") && len(shards) == 0 {
			continue
		}
		out = append(out, row{id: id})
		if st.expanded[id] {
			out = append(out, shards...)
		}
	}
	return out
}

func (st *State) visible(t *Task, parent string) bool {
	if st.failedOnly && !failure(st.status(t)) {
		return false
	}
	if st.filter == "" {
		return true
	}
	f := strings.ToLower(st.filter)
	return strings.Contains(strings.ToLower(t.ID), f) || parent != "" && strings.Contains(strings.ToLower(parent), f)
}

func failure(s schema.Status) bool {
	return s == schema.StatusFailed || s == schema.StatusTimedOut || s == schema.StatusCancelled
}

func (st *State) status(t *Task) schema.Status {
	if !t.Group || len(t.Shards) == 0 || t.Status != StatusPending && t.Status != StatusRunning {
		return t.Status
	}
	var running, pending, failed, skipped bool
	first := st.tasks[t.Shards[0]].Status
	same := true
	var bad schema.Status
	for _, id := range t.Shards {
		s := st.tasks[id].Status
		same = same && s == first
		switch {
		case s == StatusRunning:
			running = true
		case s == StatusPending:
			pending = true
		case failure(s):
			if !failed || s == schema.StatusFailed {
				bad = s
			}
			failed = true
		case s == schema.StatusSkipped:
			skipped = true
		}
	}
	switch {
	case running || pending && (failed || skipped || !same):
		return StatusRunning
	case same:
		return first
	case failed:
		return bad
	case skipped:
		return schema.StatusSkipped
	default:
		return schema.StatusPassed
	}
}

func (st *State) progress(t *Task) (done, total int) {
	for _, id := range t.Shards {
		if strings.HasSuffix(id, checkSuffix) {
			continue
		}
		total++
		if s := st.tasks[id].Status; s != StatusPending && s != StatusRunning {
			done++
		}
	}
	return done, total
}

func (st *State) logLines() int {
	_, _, _, pane := st.layout(max(0, st.height-2))
	return max(1, pane-2)
}
