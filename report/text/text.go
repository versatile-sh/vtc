// Package text renders runs, plans and comparisons for a terminal, and prints one line per step start and end while a gate runs.
package text

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/gate-engine/port"
	"github.com/versatile-sh/gate-engine/schema"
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
		if s.Status == schema.StatusPassed || s.Status == schema.StatusSkipped {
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
	for _, s := range r.Steps {
		if s.Status == schema.StatusSkipped {
			fmt.Fprintf(w, "SKIPPED %s: %s\n", s.ID, s.Reason)
		}
	}
	ratio := ""
	if r.WallMS > 0 {
		ratio = fmt.Sprintf(" (%.1fx)", float64(sum)/float64(r.WallMS))
	}
	fmt.Fprintf(w, "\ntotal wall %s, sum of step walls %s%s\n", ms(r.WallMS), ms(sum), ratio)
	return nil
}

// Plan prints the waves of a gate with the needs and locks of each step.
func (Reporter) Plan(w io.Writer, gate string, waves []port.Wave) error {
	n := 0
	var all []schema.StepRun
	for _, wave := range waves {
		n += len(wave.Steps)
		for _, s := range wave.Steps {
			all = append(all, schema.StepRun{ID: s.ID})
		}
	}
	width := idWidth(all)
	fmt.Fprintf(w, "gate %s: %s in %s\n", gate, plural(n, "step"), plural(len(waves), "wave"))
	for i, wave := range waves {
		fmt.Fprintf(w, "wave %d\n", i+1)
		for _, s := range wave.Steps {
			line := fmt.Sprintf("  %-*s", width, s.ID)
			if len(s.Needs) > 0 {
				line += "  needs " + strings.Join(s.Needs, ",")
			}
			if len(s.Locks) > 0 {
				line += "  locks " + strings.Join(s.Locks, ",")
			}
			fmt.Fprintln(w, strings.TrimRight(line, " "))
		}
	}
	return nil
}

// Compare prints SAME or DIFF per step and one final verdict line.
func (Reporter) Compare(w io.Writer, c port.Comparison) error {
	diff := 0
	for _, r := range c.Rows {
		if r.Same {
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
