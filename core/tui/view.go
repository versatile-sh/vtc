package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/schema"
)

// The smallest terminal the view draws in; below it the view shows one line saying so.
const (
	MinWidth  = 20
	MinHeight = 5
)

const (
	nameMin     = 14
	barCells    = 6
	stateCells  = 10
	timeCells   = 7
	pkgCells    = 8
	testCells   = 17
	paneMin     = 5
	failRowsMax = 5
	summaryRows = 5
)

var palette = map[schema.Status]string{
	schema.StatusPassed:    "32",
	schema.StatusFailed:    "31",
	schema.StatusTimedOut:  "31",
	schema.StatusCancelled: "33",
	schema.StatusSkipped:   "2",
	StatusRunning:          "36",
	StatusPending:          "2",
	StatusCached:           "35",
	StatusUnaffected:       "34",
}

// KeyHelp is the key table the ? key shows.
var KeyHelp = [][2]string{
	{"up/down, k/j", "select a shard or a failure; scroll in the log pane"},
	{"right/left, l/h, space", "expand or collapse a split step"},
	{"tab", "move between the shards and the failures"},
	{"enter / esc", "focus the log pane / back to the list"},
	{"pgup/pgdn, home/end", "scroll the log pane"},
	{"f", "follow the end of the log"},
	{"/", "filter tasks by text; enter keeps it, esc clears it"},
	{"e", "show only failed tasks"},
	{"o", "show the path of the full log"},
	{"c", "cancel the run, after y"},
	{"q, ctrl-c", "quit; a running run is cancelled first"},
	{"?", "this help"},
}

// View renders the state as exactly height lines of exactly width cells.
func View(st State, width, height int) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	out := make([]string, height)
	if width < MinWidth || height < MinHeight {
		out[0] = Fit(tooSmall(width, height), width)
		for i := 1; i < height; i++ {
			out[i] = Fit("", width)
		}
		return out
	}
	st.width, st.height = width, height
	out[0] = Fit(st.header(), width)
	out[height-1] = Fit(st.footer(), width)
	body := height - 2
	if st.mode == modeHelp {
		copy(out[1:], st.help(width, body))
		return out
	}
	hl, hs, hf, hp := st.layout(body)
	at := 1
	for _, section := range [][]string{st.shardList(width, hl), st.summaryBlock(width, hs), st.failureList(width, hf), st.pane(width, hp)} {
		copy(out[at:], section)
		at += len(section)
	}
	return out
}

func (st *State) layout(body int) (list, summary, failures, pane int) {
	rem := body - min(paneMin, max(1, body-3))
	list = 1 + max(1, len(st.rows()))
	if st.ended && body >= 16 {
		summary = summaryRows
	}
	if len(st.failures) > 0 && body >= 10 {
		failures = 1 + min(len(st.failures), failRowsMax)
	}
	for list+summary+failures > rem {
		switch {
		case failures > 4:
			failures--
		case list > 6:
			list--
		case summary > 0:
			summary = 0
		case failures > 3 && st.focus != FocusFailures:
			failures = 0
		case failures > 3:
			failures--
		case list > 3:
			list--
		case failures > 0 && st.focus != FocusFailures:
			failures = 0
		case failures > 0:
			failures--
		case list > 1:
			list--
		default:
			return list, summary, failures, max(0, body-list)
		}
	}
	return list, summary, failures, body - list - summary - failures
}

func tooSmall(width, height int) string {
	for _, msg := range []string{
		fmt.Sprintf("terminal too small (%dx%d, needs %dx%d)", width, height, MinWidth, MinHeight),
		fmt.Sprintf("too small, needs %dx%d", MinWidth, MinHeight),
		fmt.Sprintf("too small %dx%d", MinWidth, MinHeight),
		fmt.Sprintf("needs %dx%d", MinWidth, MinHeight),
	} {
		if Width(msg) <= width {
			return msg
		}
	}
	return "small"
}

func (st *State) paint(code, s string) string {
	if !st.color || code == "" || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + reset
}

func (st *State) header() string {
	counts := map[schema.Status]int{}
	var pass, fail, skip int
	for _, t := range st.tasks {
		pass, fail, skip = pass+t.Passed, fail+t.Failed, skip+t.Skipped
		if t.Group && len(t.Shards) > 0 {
			continue
		}
		s := t.Status
		if s == schema.StatusTimedOut || s == schema.StatusCancelled {
			s = schema.StatusFailed
		}
		counts[s]++
	}
	elapsed := st.now.Sub(st.start)
	if st.ended {
		elapsed = st.wall
	}
	parts := []string{"shinsoku"}
	if st.ended {
		parts = append(parts, st.paint(palette[st.runStatus], strings.ToUpper(string(st.runStatus))))
	}
	parts = append(parts, duration(elapsed))
	if eta, ok := st.eta(); ok && !st.ended {
		parts = append(parts, "eta "+duration(eta))
	}
	for _, s := range []schema.Status{StatusRunning, schema.StatusPassed, schema.StatusFailed, StatusCached, StatusUnaffected, schema.StatusSkipped} {
		n := counts[s]
		if n == 0 && s != StatusRunning && s != schema.StatusPassed && s != schema.StatusFailed || st.ended && s == StatusRunning {
			continue
		}
		text := fmt.Sprintf("%s %d", s, n)
		if n > 0 {
			text = st.paint(palette[s], text)
		}
		parts = append(parts, text)
		if s == schema.StatusFailed && pass+fail+skip > 0 {
			parts = append(parts, "tests "+st.counts(pass, fail, skip))
		}
	}
	if st.note != "" {
		parts = append(parts, st.paint("2", st.note))
	}
	return strings.Join(parts, "  ")
}

func (st *State) counts(pass, fail, skip int) string {
	f := fmt.Sprintf("✗%d", fail)
	if fail > 0 {
		f = st.paint("31", f)
	}
	return st.paint("32", fmt.Sprintf("✓%d", pass)) + " " + f + " " + st.paint("2", fmt.Sprintf("○%d", skip))
}

func (st *State) eta() (time.Duration, bool) {
	var sum, longest time.Duration
	known := false
	for _, id := range st.order {
		t := st.tasks[id]
		leaves := []*Task{t}
		if t.Group && len(t.Shards) > 0 {
			leaves = leaves[:0]
			for _, sid := range t.Shards {
				leaves = append(leaves, st.tasks[sid])
			}
		}
		for _, l := range leaves {
			if l.Est <= 0 {
				continue
			}
			known = true
			var rem time.Duration
			switch l.Status {
			case StatusPending:
				rem = l.Est
			case StatusRunning:
				rem = max(0, l.Est-st.now.Sub(l.Start))
			}
			sum += rem
			longest = max(longest, rem)
		}
	}
	if !known {
		return 0, false
	}
	return max(longest, sum/time.Duration(st.jobs)), true
}

func (st *State) footer() string {
	var tags []string
	if st.filter != "" && st.mode != modeFilter {
		tags = append(tags, "[/"+st.filter+"]")
	}
	if st.failedOnly {
		tags = append(tags, "[failed only]")
	}
	prefix := strings.Join(append(tags, ""), " ")
	switch {
	case st.mode == modeFilter:
		return "filter: " + st.filter + "_  (enter keeps, esc clears)"
	case st.mode == modeConfirm:
		return st.paint("33", "cancel the run? y cancels, any other key keeps it running")
	case st.message != "":
		return prefix + st.message
	case st.ended:
		return prefix + fmt.Sprintf("run %s in %s: q quits and prints the summary", strings.ToUpper(string(st.runStatus)), duration(st.wall))
	case st.focus == FocusLog:
		follow := "off"
		if st.follow {
			follow = "on"
		}
		return prefix + "up/down pgup/pgdn home/end scroll  f follow (" + follow + ")  o path  esc back  ? keys"
	case st.focus == FocusFailures:
		return prefix + "up/down select a failure  enter read it  tab shards  esc back  ? keys"
	default:
		return prefix + "up/down select  enter log  tab failures  / filter  e failed  c cancel  ? keys  q quit"
	}
}

func (st *State) help(width, height int) []string {
	out := make([]string, height)
	lines := []string{"keys (any key closes)"}
	for _, k := range KeyHelp {
		lines = append(lines, fmt.Sprintf("  %-24s %s", k[0], k[1]))
	}
	for i := range out {
		text := ""
		if i < len(lines) {
			text = lines[i]
		}
		out[i] = Fit(text, width)
	}
	return out
}

func (st *State) section(title string, width int) string {
	line := "─ " + title + " "
	if w := Width(line); w < width {
		line += strings.Repeat("─", width-w)
	}
	return Fit(st.paint("2", line), width)
}

func (st *State) shardList(width, height int) []string {
	out := make([]string, height)
	if height == 0 {
		return out
	}
	rows := st.rows()
	done, total := 0, 0
	for _, t := range st.tasks {
		if t.Group && len(t.Shards) > 0 {
			continue
		}
		total++
		if t.Status != StatusPending && t.Status != StatusRunning {
			done++
		}
	}
	out[0] = st.section(fmt.Sprintf("shards %d/%d done", done, total), width)
	body := height - 1
	at := max(0, indexOf(rows, st.selected))
	offset := max(0, at-body+1)
	for i := range body {
		k := offset + i
		switch {
		case k < len(rows):
			out[1+i] = st.row(rows[k], width)
		case k == 0:
			out[1+i] = Fit("  no task matches", width)
		default:
			out[1+i] = Fit("", width)
		}
	}
	return out
}

func (st *State) rowStats(t *Task) (pkgDone, pkgs, pass, fail, skip int) {
	if !t.Group || len(t.Shards) == 0 {
		return t.PkgDone, t.Pkgs, t.Passed, t.Failed, t.Skipped
	}
	for _, id := range t.Shards {
		s := st.tasks[id]
		pkgDone, pkgs, pass, fail, skip = pkgDone+s.PkgDone, pkgs+s.Pkgs, pass+s.Passed, fail+s.Failed, skip+s.Skipped
	}
	return pkgDone, pkgs, pass, fail, skip
}

func (st *State) spent(t *Task, status schema.Status) time.Duration {
	if status == schema.StatusPassed || status == StatusCached {
		return t.Est
	}
	return min(st.elapsed(t, status), t.Est)
}

func (st *State) bar(t *Task, status schema.Status) string {
	est, spent := t.Est, st.spent(t, status)
	if t.Group && len(t.Shards) > 0 {
		est, spent = 0, 0
		for _, id := range t.Shards {
			s := st.tasks[id]
			est += s.Est
			spent += st.spent(s, st.status(s))
		}
	}
	if est <= 0 {
		return strings.Repeat(" ", barCells+2)
	}
	filled := int(float64(barCells)*float64(spent)/float64(est) + 0.5)
	filled = min(max(filled, 0), barCells)
	return "[" + strings.Repeat("█", filled) + strings.Repeat("·", barCells-filled) + "]"
}

func (st *State) elapsed(t *Task, status schema.Status) time.Duration {
	switch {
	case status == StatusRunning && !t.Start.IsZero():
		return st.now.Sub(t.Start)
	case status == StatusPending || status == StatusRunning:
		return 0
	case status == schema.StatusPassed && t.Duration == 0:
		return t.Est
	default:
		return t.Duration
	}
}

func (st *State) row(r row, width int) string {
	t := st.tasks[r.id]
	mark := "  "
	name := r.id
	if r.depth > 0 {
		name = t.ID
	}
	if r.id == st.selected && !st.onFailure {
		mark = "> "
		if st.focus == FocusList {
			name = st.paint("1", name)
		}
	}
	lead := strings.Repeat("  ", r.depth)
	if t.Group {
		arrow := "▸ "
		if st.expanded[t.ID] {
			arrow = "▾ "
		}
		lead += arrow
	} else if r.depth == 0 {
		lead += "  "
	}
	left := mark + lead + name
	if t.Group {
		if done, total := st.progress(t); total > 0 {
			left += fmt.Sprintf(" %d/%d", done, total)
		}
	}
	status := st.status(t)
	pkgDone, pkgs, pass, fail, skip := st.rowStats(t)
	pk := ""
	switch {
	case pkgs > 0:
		pk = fmt.Sprintf("%d/%d", pkgDone, pkgs)
	case pkgDone > 0:
		pk = fmt.Sprint(pkgDone)
	}
	tests := ""
	if pass+fail+skip > 0 {
		tests = st.counts(pass, fail, skip)
	}
	cols := []string{
		Fit(st.paint(palette[status], string(status)), stateCells),
		fmt.Sprintf("%*s", timeCells, st.taskDuration(t, status)),
		st.bar(t, status),
		fmt.Sprintf("%*s", pkgCells, pk),
		Fit(tests, testCells),
	}
	widths := []int{stateCells, timeCells, barCells + 2, pkgCells, testCells}
	room := width
	var shown []string
	for i, c := range cols {
		if room-widths[i]-1 < nameMin {
			break
		}
		room -= widths[i] + 1
		shown = append(shown, c)
	}
	if len(shown) == 0 {
		return Fit(left, width)
	}
	return Fit(left, room) + " " + strings.Join(shown, " ")
}

func (st *State) taskDuration(t *Task, status schema.Status) string {
	start, took := t.Start, t.Duration
	if t.Group {
		for _, id := range t.Shards {
			s := st.tasks[id]
			if !s.Start.IsZero() && (start.IsZero() || s.Start.Before(start)) {
				start = s.Start
			}
			took = max(took, s.Duration)
		}
	}
	switch {
	case status == StatusRunning && !start.IsZero():
		return duration(st.now.Sub(start))
	case status == StatusPending || status == StatusRunning || took == 0:
		return ""
	default:
		return duration(took)
	}
}

func (st *State) failureList(width, height int) []string {
	out := make([]string, height)
	if height == 0 {
		return out
	}
	title := fmt.Sprintf("failures %d", st.failTotal)
	if st.failTotal > len(st.failures) {
		title += fmt.Sprintf(" (%d shown)", len(st.failures))
	}
	out[0] = st.section(title, width)
	body := height - 1
	offset := max(0, st.failAt-body+1)
	for i := range body {
		k := offset + i
		if k >= len(st.failures) {
			out[1+i] = Fit("", width)
			continue
		}
		f := st.failures[k]
		mark := "  "
		if k == st.failAt && st.onFailure {
			mark = "> "
		}
		name := f.Test
		if name == "" {
			name = "(package)"
		}
		out[1+i] = Fit(st.paint("31", mark+f.Package)+" "+name+"  "+st.paint("2", f.headline()), width)
	}
	return out
}

func (st *State) pane(width, height int) []string {
	out := make([]string, height)
	for i := range out {
		out[i] = Fit("", width)
	}
	if height == 0 {
		return out
	}
	if st.onFailure && st.failAt < len(st.failures) {
		return st.failurePane(out, width)
	}
	t := st.tasks[st.selected]
	if t == nil {
		return out
	}
	status := st.status(t)
	title := t.ID + "  " + st.paint(palette[status], string(status))
	if d := st.taskDuration(t, status); d != "" {
		title += " " + d
	}
	if t.Reason != "" {
		title += "  " + t.Reason
	}
	if st.focus == FocusLog {
		title = st.paint("1", "▌") + title
	}
	out[0] = Fit(title, width)
	if height == 1 {
		return out
	}
	where := "full log: " + t.Log
	switch {
	case t.Group:
		where = "shards of " + t.ID
	case t.Log == "":
		where = "no log yet"
	case t.Out.Dropped() > 0:
		where = fmt.Sprintf("%d earlier lines only in the full log: %s", t.Out.Dropped(), t.Log)
	}
	out[1] = Fit(st.paint("2", where), width)
	lines := height - 2
	if t.Group {
		for i, id := range t.Shards {
			if i >= lines {
				break
			}
			s := st.tasks[id]
			ss := st.status(s)
			out[2+i] = Fit(fmt.Sprintf("  %s  %s %s", id, st.paint(palette[ss], string(ss)), st.taskDuration(s, ss)), width)
		}
		return out
	}
	top := st.top
	if st.follow {
		top = max(t.Out.Dropped(), t.Out.Total()-lines)
	}
	for i := range lines {
		line := t.Out.Line(top + i)
		if !st.color {
			line = Strip(line)
		}
		out[2+i] = Fit(line, width)
	}
	return out
}

func (st *State) failurePane(out []string, width int) []string {
	f := st.failures[st.failAt]
	name := f.Test
	if name == "" {
		name = "(package)"
	}
	title := st.paint("31", "failed") + " " + f.Package + " " + name
	if st.focus == FocusLog {
		title = st.paint("1", "▌") + title
	}
	out[0] = Fit(title, width)
	if len(out) == 1 {
		return out
	}
	out[1] = Fit(st.paint("2", fmt.Sprintf("failure %d of %d, from shard %s", st.failAt+1, len(st.failures), f.ID)), width)
	lines := len(out) - 2
	top := st.top
	if st.follow {
		top = max(0, f.out.Total()-lines)
	}
	for i := range lines {
		line := f.out.Line(top + i)
		if !st.color {
			line = Strip(line)
		}
		out[2+i] = Fit(line, width)
	}
	return out
}

func (st *State) summaryBlock(width, height int) []string {
	out := make([]string, height)
	if height == 0 {
		return out
	}
	out[0] = st.section("summary", width)
	lines := Summary(*st)
	for i := 1; i < height; i++ {
		text := ""
		if i-1 < len(lines) {
			text = lines[i-1]
		}
		out[i] = Fit(text, width)
	}
	return out
}

func duration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	d = d.Round(time.Second)
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}
