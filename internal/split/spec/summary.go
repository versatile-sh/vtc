package spec

import (
	"fmt"
	"strings"
	"time"
)

var markdown = strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "<", "&lt;", ">", "&gt;", "|", "\\|", "@", "&#64;")

// Markdown renders the verdict for a CI step summary; names and messages from the run are escaped.
func (v Verdict) Markdown() string {
	var b strings.Builder
	state := "passed"
	switch {
	case len(v.Incomplete) > 0:
		state = "INCOMPLETE"
	case !v.OK():
		state = "failed"
	}
	fmt.Fprintf(&b, "## %s: %s\n\n%d specs planned, %d ran. Tests: %d passed, %d failed, %d skipped, %d flaky.\n\n", markdown.Replace(v.Task), state, v.Planned, len(v.Specs), v.Passed, v.Failed, v.Skipped, v.Flaky)
	if len(v.Incomplete) == 0 {
		b.WriteString("Completeness: every planned spec ran exactly once.\n\n")
	}
	for _, line := range v.Earlier() {
		b.WriteString(markdown.Replace(line) + ".\n\n")
	}
	b.WriteString("| shard | specs | tests | failed | wall | exit |\n| ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, s := range v.Shards {
		fmt.Fprintf(&b, "| %d | %d | %d | %d | %s | %d |\n", s.Index, s.Specs, s.Tests, s.Failed, s.Wall.Round(100*time.Millisecond), s.ExitCode)
	}
	failed, flaky := v.Lines()
	for _, part := range []struct {
		title string
		rows  []string
	}{{"Not proven complete", v.Incomplete}, {"Failed shards", v.Failures}, {"Over a limit", v.Over}, {"Allowed", v.Within}, {"Failed", failed}, {"Flaky (failed, then passed on retry)", flaky}} {
		if len(part.rows) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n%s:\n\n", part.title)
		for _, r := range part.rows {
			fmt.Fprintf(&b, "- %s\n", markdown.Replace(strings.ReplaceAll(r, "\n", " ")))
		}
	}
	return b.String()
}
