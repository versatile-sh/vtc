// Package compare proves parity of two runs: each step must be in both, with the same commands, status and exit code.
package compare

import (
	"fmt"
	"slices"

	"github.com/versatile-sh/gate-engine/port"
	"github.com/versatile-sh/gate-engine/schema"
)

// Runs compares a and b step by step, in the step order of a followed by the steps only b has.
func Runs(a, b schema.Report) port.Comparison {
	inB := make(map[string]schema.StepRun, len(b.Steps))
	for _, s := range b.Steps {
		inB[s.ID] = s
	}
	seen := make(map[string]bool, len(a.Steps))
	c := port.Comparison{A: a.Name, B: b.Name}
	for _, sa := range a.Steps {
		seen[sa.ID] = true
		sb, ok := inB[sa.ID]
		if !ok {
			c.Rows = append(c.Rows, port.Row{ID: sa.ID, Reason: "only in " + a.Name})
			continue
		}
		c.Rows = append(c.Rows, step(sa, sb))
	}
	for _, sb := range b.Steps {
		if !seen[sb.ID] {
			c.Rows = append(c.Rows, port.Row{ID: sb.ID, Reason: "only in " + b.Name})
		}
	}
	return c
}

// Same reports whether every row of c is the same.
func Same(c port.Comparison) bool {
	for _, r := range c.Rows {
		if !r.Same {
			return false
		}
	}
	return true
}

func step(a, b schema.StepRun) port.Row {
	row := port.Row{ID: a.ID}
	switch {
	case !slices.Equal(a.Run, b.Run):
		row.Reason = "commands differ"
	case a.Status != b.Status:
		row.Reason = fmt.Sprintf("status %s vs %s", a.Status, b.Status)
	case a.ExitCode != b.ExitCode:
		row.Reason = fmt.Sprintf("exit code %d vs %d", a.ExitCode, b.ExitCode)
	default:
		row.Same = true
	}
	return row
}
