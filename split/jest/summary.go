package jest

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Summary renders the Markdown of a split run, one Results per shard: totals, a row per shard,
// the failing files with the first line of their message, and the slowest files.
func Summary(shards ...Results) string {
	var files []FileResult
	var tests, passed, failed, skipped int
	for _, s := range shards {
		files = append(files, s.Files...)
		for _, f := range s.Files {
			for _, t := range f.Tests {
				switch t.Status {
				case StatusPassed:
					passed++
				case StatusFailed:
					failed++
				default:
					skipped++
				}
				tests++
			}
		}
	}
	var b strings.Builder
	verdict := "passed"
	if failed > 0 || slices.ContainsFunc(files, func(f FileResult) bool { return f.Status == StatusFailed }) {
		verdict = "failed"
	}
	fmt.Fprintf(&b, "Jest %s: %d files, %d tests, %d passed, %d failed, %d skipped.\n\n", verdict, len(files), tests, passed, failed, skipped)
	b.WriteString("| Shard | Files | Tests | Failed | Wall |\n| --- | ---: | ---: | ---: | ---: |\n")
	for i, s := range shards {
		var n, bad int
		var lo, hi int64
		for j, f := range s.Files {
			n += len(f.Tests)
			for _, t := range f.Tests {
				if t.Status == StatusFailed {
					bad++
				}
			}
			if j == 0 || f.Start < lo {
				lo = f.Start
			}
			hi = max(hi, f.End)
		}
		fmt.Fprintf(&b, "| %d | %d | %d | %d | %s |\n", i+1, len(s.Files), n, bad, (time.Duration(hi-lo) * time.Millisecond).String())
	}
	var bad []FileResult
	for _, f := range files {
		if f.Status == StatusFailed {
			bad = append(bad, f)
		}
	}
	if len(bad) > 0 {
		b.WriteString("\nFailing files:\n\n")
		slices.SortFunc(bad, func(x, y FileResult) int { return strings.Compare(x.Path, y.Path) })
		for _, f := range bad {
			fmt.Fprintf(&b, "- `%s`: %s\n", f.Path, cell(firstLine(f)))
		}
	}
	slow := slices.Clone(files)
	slices.SortFunc(slow, func(x, y FileResult) int {
		if x.Duration() != y.Duration() {
			return int(y.Duration() - x.Duration())
		}
		return strings.Compare(x.Path, y.Path)
	})
	if len(slow) > 5 {
		slow = slow[:5]
	}
	if len(slow) > 0 {
		b.WriteString("\nSlowest files:\n\n")
		for _, f := range slow {
			fmt.Fprintf(&b, "- `%s`: %s\n", f.Path, f.Duration())
		}
	}
	return b.String()
}

func firstLine(f FileResult) string {
	for _, t := range f.Tests {
		if t.Status == StatusFailed {
			return "failed: " + t.Name
		}
	}
	line, _, _ := strings.Cut(strings.TrimSpace(f.Message), "\n")
	if line == "" {
		return "failed to run"
	}
	return line
}

func cell(s string) string {
	return strings.NewReplacer("|", "\\|", "\r", " ", "\n", " ").Replace(s)
}
