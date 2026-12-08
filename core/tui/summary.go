package tui

import (
	"fmt"
	"strings"
	"time"
)

const headlineScan = 24

func (f *failed) headline() string {
	for i := f.out.Dropped(); i < min(f.out.Total(), f.out.Dropped()+headlineScan); i++ {
		line := strings.TrimSpace(Strip(f.out.Line(i)))
		if line != "" && !strings.HasPrefix(line, "=== ") && !strings.HasPrefix(line, "--- ") {
			return line
		}
	}
	return ""
}

func size(kib int64) string {
	switch {
	case kib >= 1<<20:
		return fmt.Sprintf("%.1f GiB", float64(kib)/(1<<20))
	case kib >= 1<<10:
		return fmt.Sprintf("%.0f MiB", float64(kib)/(1<<10))
	default:
		return fmt.Sprintf("%d KiB", kib)
	}
}

// Summary is what a run ends with, as plain text: wall, CPU and peak memory, the slowest shard, the balance spread and the test counts.
func Summary(st State) []string {
	var slow, fast *Task
	var pass, fail, skip, pkgDone, pkgs, shards int
	for _, t := range st.tasks {
		pass, fail, skip, pkgDone, pkgs = pass+t.Passed, fail+t.Failed, skip+t.Skipped, pkgDone+t.PkgDone, pkgs+t.Pkgs
		if t.SplitOf == "" || t.Duration <= 0 || strings.HasSuffix(t.ID, checkSuffix) {
			continue
		}
		shards++
		if slow == nil || t.Duration > slow.Duration || t.Duration == slow.Duration && t.ID < slow.ID {
			slow = t
		}
		if fast == nil || t.Duration < fast.Duration || t.Duration == fast.Duration && t.ID < fast.ID {
			fast = t
		}
	}
	lines := []string{fmt.Sprintf("wall %s  cpu %s  peak rss %s", duration(st.wall), duration(st.cpu), size(st.rssKiB))}
	if slow == nil {
		return append(lines, "no shard ran", testLine(pass, fail, skip, pkgDone, pkgs, st.failTotal))
	}
	spread := slow.Duration - fast.Duration
	ratio := float64(slow.Duration) / float64(fast.Duration)
	lines = append(lines,
		fmt.Sprintf("slowest shard %s %s", slow.ID, duration(slow.Duration)),
		fmt.Sprintf("balance spread %s, slowest over fastest %.2fx across %d shards", duration(spread.Round(time.Millisecond)), ratio, shards),
		testLine(pass, fail, skip, pkgDone, pkgs, st.failTotal),
	)
	return lines
}

func testLine(pass, fail, skip, pkgDone, pkgs, failures int) string {
	return fmt.Sprintf("tests %d passed, %d failed, %d skipped  packages %d/%d  failures listed %d", pass, fail, skip, pkgDone, pkgs, failures)
}
