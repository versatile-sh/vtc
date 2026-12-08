// Package text renders runs, plans and comparisons for a terminal, and prints one line per step start and end while a gate runs.
package text

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

// Tail returns the last n lines of a log file.
type Tail func(path string, n int) ([]string, error)

// Reporter implements port.Reporter; Lines is how many log lines a failure shows.
type Reporter struct {
	Tail  Tail
	Lines int
}

// Run prints the steps by wall time, the failures with the end of their logs, and the total wall against the sum of step walls.
func (t Reporter) Run(w io.Writer, dir port.RunDir, r schema.Report) error {
	mode := string(r.Mode)
	if r.Mode == schema.ModeParallel {
		mode = fmt.Sprintf("parallel, %d jobs", r.Jobs)
	}
	fmt.Fprintf(w, "run %s: gate %s, %s, %s\n", r.Name, r.Gate, mode, strings.ToUpper(string(r.Status)))
	if r.Git != nil {
		dirty := ""
		if r.Git.Dirty {
			dirty = " (dirty)"
		}
		fmt.Fprintf(w, "head %s%s\n", r.Git.Head, dirty)
	}
	steps := slices.Clone(r.Steps)
	slices.SortStableFunc(steps, func(a, b schema.StepRun) int { return int(b.WallMS - a.WallMS) })
	width := idWidth(steps)
	var sum int64
	for _, s := range steps {
		sum += s.WallMS
		fmt.Fprintf(w, "  %-*s  %-9s  %8s  cpu %8s  rss %s\n", width, s.ID, s.Status, ms(s.WallMS), ms(s.UserCPUMS+s.SystemCPUMS), rss(s.PeakRSSKiB))
	}
	for _, s := range r.Steps {
		if s.Status == schema.StatusPassed || s.Status == schema.StatusSkipped || s.Status == schema.StatusUnaffected || s.Status == schema.StatusCached {
			continue
		}
		fmt.Fprintf(w, "\n%s %s: %s\n", strings.ToUpper(string(s.Status)), s.ID, s.Reason)
		if s.Log == "" {
			continue
		}
		path := filepath.Join(dir.Path, s.Log)
		fmt.Fprintf(w, "  log %s\n", path)
		if t.Tail == nil {
			continue
		}
		lines, err := t.Tail(path, max(1, t.Lines))
		if err != nil {
			fmt.Fprintf(w, "  (log unreadable: %v)\n", err)
			continue
		}
		for _, l := range lines {
			fmt.Fprintf(w, "  | %s\n", l)
		}
	}
	unaffected := 0
	for _, s := range r.Steps {
		switch {
		case s.Status == schema.StatusSkipped:
			fmt.Fprintf(w, "SKIPPED %s: %s\n", s.ID, s.Reason)
		case s.Status == schema.StatusUnaffected:
			unaffected++
			fmt.Fprintf(w, "UNAFFECTED %s: %s\n", s.ID, s.Reason)
		case s.Status == schema.StatusCached:
			fmt.Fprintf(w, "CACHED %s: %s\n", s.ID, s.Reason)
		case s.ReusedFrom != "":
			fmt.Fprintf(w, "REUSED %s: from run %s\n", s.ID, s.ReusedFrom)
		}
	}
	if sel := r.Selection; sel != nil {
		for _, d := range sel.Steps {
			if d.Decision == schema.DecisionNarrowed && len(d.Unaffected) > 0 {
				fmt.Fprintf(w, "UNAFFECTED %s: %s, not run and not passed: %s\n", d.ID, plural(len(d.Unaffected), "package"), strings.Join(d.Unaffected, " "))
			}
		}
		fmt.Fprintf(w, "selection since %s: %s changed, %s unaffected", sel.Since, plural(sel.Changed, "file"), plural(unaffected, "step"))
		if sel.All != "" {
			fmt.Fprintf(w, "; every step affected: %s", sel.All)
		}
		if sel.Forced {
			fmt.Fprint(w, "; forced")
		}
		fmt.Fprintln(w)
		if unaffected == len(r.Steps) {
			fmt.Fprintln(w, "nothing affected: no step ran")
		}
	}
	ratio := ""
	if r.WallMS > 0 {
		ratio = fmt.Sprintf(" (%.1fx)", float64(sum)/float64(r.WallMS))
	}
	fmt.Fprintf(w, "\ntotal wall %s, sum of step walls %s%s\n", ms(r.WallMS), ms(sum), ratio)
	return nil
}

// Plan prints the waves of a gate with the needs, locks and estimate of each step, the balance of each split step, and the selection.
func (Reporter) Plan(w io.Writer, p port.PlanView) error {
	defer planCache(w, p.Cache)
	defer planSelection(w, p.Selection)
	n := 0
	var all []schema.StepRun
	for _, wave := range p.Waves {
		n += len(wave.Steps)
		for _, s := range wave.Steps {
			all = append(all, schema.StepRun{ID: s.ID})
		}
	}
	width := idWidth(all)
	fmt.Fprintf(w, "%s: %s in %s\n", p.Gate, plural(n, "step"), plural(len(p.Waves), "wave"))
	for i, wave := range p.Waves {
		fmt.Fprintf(w, "wave %d\n", i+1)
		for _, s := range wave.Steps {
			line := fmt.Sprintf("  %-*s", width, s.ID)
			if s.SplitOf != "" && s.Estimate > 0 {
				line += "  est " + ms(s.Estimate.Milliseconds())
			}
			if len(s.Needs) > 0 {
				line += "  needs " + strings.Join(s.Needs, ",")
			}
			if len(s.Locks) > 0 {
				line += "  locks " + strings.Join(s.Locks, ",")
			}
			if s.Isolate != "" {
				line += "  isolate " + s.Isolate
			}
			fmt.Fprintln(w, strings.TrimRight(line, " "))
		}
	}
	for _, sp := range p.Splits {
		line := fmt.Sprintf("split %s by %s: %s", sp.ID, sp.Splitter, plural(sp.Shards, "shard"))
		if sp.Balanced {
			ratio := 1.0
			if sp.Max > 0 {
				ratio = float64(sp.Min) / float64(sp.Max)
			}
			line += fmt.Sprintf(", est max %s min %s, balance %.2f", ms(sp.Max.Milliseconds()), ms(sp.Min.Milliseconds()), ratio)
		} else {
			line += ", UNBALANCED"
		}
		if sp.Note != "" {
			line += ": " + sp.Note
		}
		fmt.Fprintln(w, line)
	}
	return nil
}

func planSelection(w io.Writer, sel *schema.Selection) {
	if sel == nil {
		return
	}
	fmt.Fprintf(w, "selection since %s: %s changed", sel.Since, plural(sel.Changed, "file"))
	if sel.Base != "" {
		fmt.Fprintf(w, " from merge base %s", sel.Base)
	}
	fmt.Fprintln(w)
	if sel.All != "" {
		fmt.Fprintf(w, "every step is affected: %s\n", sel.All)
	}
	if sel.Forced {
		fmt.Fprintln(w, "forced: trust is not checked")
	}
	ran := 0
	for _, d := range sel.Steps {
		if d.Decision != schema.DecisionUnaffected {
			ran++
		}
		line := fmt.Sprintf("  %-10s  %s  %s", d.Decision, d.ID, d.Rule)
		if len(d.Units) > 0 {
			line += fmt.Sprintf(" [%s]", strings.Join(d.Units, " "))
		}
		fmt.Fprintln(w, line)
	}
	if ran == 0 {
		fmt.Fprintln(w, "nothing affected: no step would run")
	}
}

// Compare prints SAME or DIFF per step, the notes on what was accepted or not compared, and one final verdict line.
func (Reporter) Compare(w io.Writer, c port.Comparison) error {
	for _, n := range c.Notes {
		fmt.Fprintf(w, "note  %s\n", n)
	}
	diff := 0
	for _, r := range c.Rows {
		if r.Same {
			if r.Detail != "" {
				fmt.Fprintf(w, "SAME  %s  (%s)\n", r.ID, r.Detail)
				continue
			}
			fmt.Fprintf(w, "SAME  %s\n", r.ID)
			continue
		}
		diff++
		fmt.Fprintf(w, "DIFF  %s: %s\n", r.ID, r.Reason)
	}
	if diff == 0 {
		fmt.Fprintf(w, "SAME: %d steps agree between %s and %s\n", len(c.Rows), c.A, c.B)
		return nil
	}
	fmt.Fprintf(w, "DIFF: %d of %d steps differ between %s and %s\n", diff, len(c.Rows), c.A, c.B)
	return nil
}

// Live prints one line when a step starts and one when it ends; Log names the log file of a step.
type Live struct {
	W   io.Writer
	Log func(id string) string
}

// Started prints the start line of a step.
func (l Live) Started(s port.Step) {
	fmt.Fprintf(l.W, "start    %s\n", s.ID)
}

// Finished prints the end line of a step: ok, FAIL, skipped, timed-out or cancelled, with its wall time.
func (l Live) Finished(r schema.StepRun) {
	switch r.Status {
	case schema.StatusPassed:
		fmt.Fprintf(l.W, "ok       %s  %s\n", r.ID, ms(r.WallMS))
	case schema.StatusSkipped:
		fmt.Fprintf(l.W, "skipped  %s  %s\n", r.ID, r.Reason)
	case schema.StatusUnaffected:
		fmt.Fprintf(l.W, "unaffected %s  %s\n", r.ID, r.Reason)
	default:
		label := "FAIL"
		if r.Status != schema.StatusFailed {
			label = strings.ToUpper(string(r.Status))
		}
		fmt.Fprintf(l.W, "%-8s %s  %s  %s  log %s\n", label, r.ID, ms(r.WallMS), r.Reason, l.Log(r.ID))
	}
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func idWidth(steps []schema.StepRun) int {
	w := 0
	for _, s := range steps {
		w = max(w, len(s.ID))
	}
	return w
}

func ms(v int64) string {
	d := time.Duration(v) * time.Millisecond
	if d >= time.Minute {
		return d.Round(time.Second).String()
	}
	return d.Round(10 * time.Millisecond).String()
}

func rss(kib int64) string {
	if kib <= 0 {
		return "-"
	}
	return fmt.Sprintf("%d MiB", (kib+512)/1024)
}

func planCache(w io.Writer, c *schema.CachePlan) {
	if c == nil {
		return
	}
	switch {
	case c.Mode == schema.CacheWrite:
		fmt.Fprintln(w, "cache: write-only, passing results are stored and none is used (--force or --serial)")
	default:
		fmt.Fprintf(w, "cache: read-write, a hit is used after %d agreements in a row\n", c.Agreements)
	}
	width := 0
	for _, s := range c.Steps {
		width = max(width, len(s.ID))
	}
	for _, s := range c.Steps {
		key := "-"
		if len(s.Key) >= 12 {
			key = s.Key[:12]
		}
		trusted := "untrusted"
		if s.Trusted {
			trusted = "trusted"
		}
		fmt.Fprintf(w, "  %-11s  %-*s  key %-12s  streak %d %s  %s\n", s.Decision, width, s.ID, key, s.Streak, trusted, s.Reason)
	}
}
