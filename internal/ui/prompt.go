package ui

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/versatile-sh/vtc/internal/insight"
)

// TemplateVersion names the shape of the prompts the app writes.
const TemplateVersion = "v1"

// Section is one part of a prompt: its heading, its paragraphs and the commands to run.
type Section struct {
	Head     string   `json:"head"`
	Lines    []string `json:"lines"`
	Commands []string `json:"commands,omitempty"`
	Note     string   `json:"note,omitempty"`
}

// Prompt is the brief for a coding agent about one finding, as sections and as Markdown, with the command that prints it.
type Prompt struct {
	Finding    int       `json:"finding"`
	Command    string    `json:"command"`
	Sections   []Section `json:"sections"`
	Provenance string    `json:"provenance"`
	Markdown   string    `json:"markdown"`
	SHA256     string    `json:"sha256"`
}

const agentNote = "Your coding agent reads the code and decides the implementation."

// PromptFor writes the prompt of f from the evidence of the corpus.
func PromptFor(f Finding, c *Corpus, p Project) Prompt {
	repo := cmp.Or(p.Name, "this repository")
	pkg, test := splitTest(f.Subject)
	first, _, _ := strings.Cut(f.Subject, ", ")
	if f.Kind == insight.KindSlowTests || f.Kind == insight.KindRegression {
		pkg, test = splitTest(first)
	}
	dir := packageDir(pkg, p.Module)
	runs := runRefs(f.Runs)
	at := ""
	if f.Commit != "" {
		at = " at " + f.Commit
	}
	evidence := []string{fmt.Sprintf("vtc measured: %s.", strings.TrimSuffix(f.Detail, "."))}
	evidence = append(evidence, fmt.Sprintf("Seen in %s %s (%s), last%s on %s.", fmt.Sprint(len(f.Runs)), plural(len(f.Runs), "run", "runs"), runs, at, cmp.Or(f.Branch, "a local branch")))
	if f.ImpactMS > 0 {
		evidence = append(evidence, fmt.Sprintf("Time at stake: %s per run.", dur(f.ImpactMS)))
	}
	run := fmt.Sprintf("go test %s -count=1", dir)
	if test != "" {
		run = fmt.Sprintf("go test %s -count=1 -run '%s' -v", dir, anchored(test))
	}
	var sec []Section
	switch f.Kind {
	case insight.KindDominantTest, insight.KindShardImbalance:
		sec = []Section{
			{Head: "Goal", Lines: []string{fmt.Sprintf("Split `%s` in `%s` so no single test sets the floor of the run.", cmp.Or(test, first), repo)}},
			{Head: "Evidence", Lines: evidence},
			{Head: "Direction", Lines: []string{"Make each independent case a separate subtest with t.Run so vtc can place the cases on different shards."}, Note: agentNote},
			{Head: "Constraints", Lines: []string{"Keep the parent test, case names, inputs, assertions and behaviour. Do not skip any case. Keep the shard count and the grouping rules of vtc.yml."}},
			{Head: "Verify", Commands: []string{run, "vtc run", "vtc compare"}},
			{Head: "Acceptance", Lines: []string{"Every case passes as its own subtest, vtc compare prints SAME for every step against the serial run, and the slowest shard is shorter than before."}},
		}
	case insight.KindFlaky:
		sec = []Section{
			{Head: "Goal", Lines: []string{fmt.Sprintf("Make `%s` in `%s` pass on the first attempt every time.", cmp.Or(test, first), repo)}},
			{Head: "Evidence", Lines: evidence},
			{Head: "Direction", Lines: []string{"Find what the test shares with others or with the clock: order, time, global state or ports. Remove that dependence."}, Note: agentNote},
			{Head: "Constraints", Lines: []string{"Keep all checks and deadlines. Do not skip the test or add sleeps or retries."}},
			{Head: "Verify", Commands: []string{fmt.Sprintf("go test -race -shuffle=on -count=100 -run '%s' %s", anchored(test), dir), fmt.Sprintf("go test -count=1 %s", dir)}},
			{Head: "Acceptance", Lines: []string{"Require 100 first-attempt passes, no race reports and a passing package suite."}},
		}
	case KindTestFailure, KindTestTimeout:
		goal := "Fix the failure of"
		if f.Kind == KindTestTimeout {
			goal = "Fix the timeout of"
		}
		sec = []Section{
			{Head: "Goal", Lines: []string{fmt.Sprintf("%s `%s` in `%s`.", goal, cmp.Or(test, first), repo)}},
			{Head: "Evidence", Lines: evidence},
			{Head: "Direction", Lines: []string{"Read the failure output in the step log, reproduce it alone and in its package, and fix the cause."}, Note: agentNote},
			{Head: "Constraints", Lines: []string{"Keep all inputs, checks and deadlines. Do not skip tests or add retries."}},
			{Head: "Verify", Commands: []string{run, fmt.Sprintf("go test %s -count=3", dir)}},
			{Head: "Acceptance", Lines: []string{"The test passes alone and in three package runs, without retries."}},
		}
	default:
		sec = []Section{
			{Head: "Goal", Lines: []string{fmt.Sprintf("%s in `%s` without changing what the tests check.", goal(f, first), repo)}},
			{Head: "Evidence", Lines: evidence},
			{Head: "Direction", Lines: []string{upper(f.Fix) + "."}, Note: agentNote},
			{Head: "Constraints", Lines: []string{"Keep all inputs, assertions and behaviour. Do not skip tests or add retries."}},
			{Head: "Verify", Commands: []string{run, "vtc run", "vtc compare"}},
			{Head: "Acceptance", Lines: []string{"vtc compare prints SAME for every step, and the time at stake falls in the next runs."}},
		}
	}
	for i := range sec {
		if sec[i].Lines == nil {
			sec[i].Lines = []string{}
		}
	}
	sec = append(sec, Section{Head: "Report back", Lines: []string{"Name the branch and the runs. Report the cause, the changed files, the timings and the command results. vtc confirms the fix after five full runs on " + cmp.Or(p.DefaultBranch, "main") + "."}})
	pr := Prompt{Finding: f.N, Command: fmt.Sprintf("vtc insight %d --prompt", f.N), Sections: sec,
		Provenance: fmt.Sprintf("Built from finding %02d (%s), template %s, evidence from runs #%d to #%d. Updated when new runs change the evidence.", f.N, f.Kind, TemplateVersion, f.First, f.Last)}
	pr.Markdown = markdown(pr)
	sum := sha256.Sum256([]byte(pr.Markdown))
	pr.SHA256 = hex.EncodeToString(sum[:])
	return pr
}

func markdown(p Prompt) string {
	var b strings.Builder
	for i, s := range p.Sections {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "## %s\n\n", s.Head)
		for _, l := range s.Lines {
			b.WriteString(l + "\n\n")
		}
		if len(s.Commands) > 0 {
			b.WriteString("```sh\n" + strings.Join(s.Commands, "\n") + "\n```\n\n")
		}
		if s.Note != "" {
			b.WriteString(s.Note + "\n\n")
		}
	}
	b.WriteString(p.Provenance + "\n")
	return strings.ReplaceAll(b.String(), "\n\n\n", "\n\n")
}

func packageDir(pkg, module string) string {
	switch {
	case module == "" || pkg == "":
		return "./..."
	case pkg == module:
		return "."
	case strings.HasPrefix(pkg, module+"/"):
		return "./" + strings.TrimPrefix(pkg, module+"/")
	}
	return pkg
}

func anchored(test string) string {
	parts := strings.Split(test, "/")
	for i, p := range parts {
		parts[i] = "^" + p + "$"
	}
	return strings.Join(parts, "/")
}

func runRefs(runs []int) string {
	refs := make([]string, 0, 6)
	for i := len(runs) - 1; i >= 0 && len(refs) < 6; i-- {
		refs = append(refs, fmt.Sprintf("#%d", runs[i]))
	}
	if len(runs) > 6 {
		refs = append(refs, "…")
	}
	return strings.Join(refs, ", ")
}

func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func goal(f Finding, subject string) string {
	switch f.Kind {
	case insight.KindSetupHeavy:
		return fmt.Sprintf("Cut the setup time of `%s`", subject)
	case insight.KindSerialPackage:
		return fmt.Sprintf("Run the independent tests of `%s` in parallel", subject)
	case insight.KindWaitBound:
		return fmt.Sprintf("Cut the waiting in `%s`", subject)
	case insight.KindSlowTests:
		return fmt.Sprintf("Make the slowest tests, led by `%s`, faster", short(subject))
	case insight.KindRegression:
		return fmt.Sprintf("Bring `%s` back to its earlier time", subject)
	}
	return upper(title(f))
}
