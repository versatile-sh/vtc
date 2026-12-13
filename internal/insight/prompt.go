package insight

import (
	"fmt"
	"io"
	"strings"
)

// PromptFindings is how many findings a prompt lists.
const PromptFindings = 5

// WritePrompt writes a compact brief an AI agent can act on: the run, the top findings with their fix class, and the
// paths of the report and of the profiles in files, all under dir.
func WritePrompt(w io.Writer, r Report, dir string, files []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Speed up the tests of this repository without changing what they check.\n")
	fmt.Fprintf(&b, "shinsoku profiled run %s of gate %s (%s): wall %s, CPU %s, test time %s, compared with %d earlier runs.\n",
		r.Run.Name, r.Run.Gate, r.Run.Status, dur(r.Run.WallMS), dur(r.Run.CPUMS), dur(r.Run.TestMS), r.History)
	fmt.Fprintf(&b, "Full report: %s/report.md; machine-readable: %s/report.json (schema %d).\n\n", dir, dir, r.Schema)
	if len(r.Findings) == 0 {
		b.WriteString("No finding crossed a threshold. Start from the slowest tests below.\n")
	} else {
		b.WriteString("Findings, largest time at stake first:\n")
	}
	for i, f := range r.Findings[:min(PromptFindings, len(r.Findings))] {
		fmt.Fprintf(&b, "%d. [%s] %s: %s (%s at stake). Fix: %s.\n", i+1, f.Kind, f.Subject, f.Detail, dur(f.ImpactMS), f.Fix)
	}
	if len(r.Tests) > 0 {
		parts := make([]string, 0, PromptFindings)
		for _, t := range r.Tests[:min(PromptFindings, len(r.Tests))] {
			parts = append(parts, fmt.Sprintf("%s %s", t.Name, dur(t.MS)))
		}
		fmt.Fprintf(&b, "\nSlowest tests: %s.\n", strings.Join(parts, ", "))
	}
	if len(files) > 0 {
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = dir + "/" + f
		}
		fmt.Fprintf(&b, "Profiles (read with go tool pprof -top <file>): %s.\n", strings.Join(paths, ", "))
	}
	b.WriteString("\nWork one finding at a time. Prove each change: shinsoku run before and after, shinsoku compare for the same verdicts, then shinsoku profile --last for the new numbers.\n")
	_, err := io.WriteString(w, b.String())
	return err
}
