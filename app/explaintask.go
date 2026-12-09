package app

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/report/term"
	"github.com/versatile-sh/shinsoku/schema"
)

type explainedTask struct {
	Task       string   `json:"task"`
	Gate       string   `json:"gate"`
	Run        []string `json:"run"`
	Dir        string   `json:"dir,omitempty"`
	Needs      []string `json:"needs,omitempty"`
	Inputs     []string `json:"inputs,omitempty"`
	Split      string   `json:"split,omitempty"`
	Select     string   `json:"select,omitempty"`
	Outcome    string   `json:"outcome"`
	Decision   string   `json:"decision"`
	Reason     string   `json:"reason"`
	Units      []string `json:"units,omitempty"`
	Unaffected int      `json:"unaffected_units,omitempty"`
	LastPass   string   `json:"last_pass,omitempty"`
	PassWhen   string   `json:"last_pass_when,omitempty"`
}

func (env Env) explainTaskCmd(ctx context.Context, stdout io.Writer, g port.Gate, cfg port.Config, s port.Step, o runOptions) error {
	work, err := narrow(ctx, env, g, cfg, o)
	if err != nil {
		return err
	}
	out := env.explainTask(g, s, work)
	if o.asJSON {
		return printJSON(stdout, out)
	}
	renderExplainTask(stdout, term.PaletteFor(stdout, env.Environ), out)
	return nil
}

func (env Env) explainTask(g port.Gate, s port.Step, work narrowed) explainedTask {
	e := explainedTask{Task: s.ID, Gate: g.Name, Run: s.Run, Dir: s.Dir, Needs: s.Needs, Inputs: s.Inputs, Outcome: "runs", Decision: schema.DecisionFull}
	if s.Split != nil {
		e.Split = s.Split.By
	}
	if s.Select != nil {
		e.Select = s.Select.By
	}
	dec := work.decision(s.ID)
	switch {
	case dec == nil:
		e.Reason = cmp.Or(work.wholeReason(s.ID), "no selection narrows it, so the task runs whole")
	case dec.Decision == schema.DecisionUnaffected:
		e.Outcome, e.Decision, e.Reason = "skipped", dec.Decision, dec.Rule
	case dec.Decision == schema.DecisionNarrowed:
		e.Outcome, e.Decision, e.Reason, e.Units, e.Unaffected = "narrowed", dec.Decision, dec.Rule, dec.Units, len(dec.Unaffected)
	default:
		e.Decision, e.Reason = dec.Decision, dec.Rule
	}
	e.LastPass, e.PassWhen = env.lastPassOf(g, s.ID)
	return e
}

func renderExplainTask(w io.Writer, p term.Palette, e explainedTask) {
	fmt.Fprintln(w, p.Bold("task "+e.Task))
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(w, "  %-9s %s\n", label, value)
		}
	}
	line("gate", e.Gate)
	line("run", strings.Join(e.Run, " && "))
	line("dir", e.Dir)
	line("needs", strings.Join(e.Needs, ", "))
	line("inputs", strings.Join(e.Inputs, ", "))
	line("split", e.Split)
	line("select", e.Select)
	outcome := p.Green(e.Outcome)
	if e.Outcome != "runs" {
		outcome = p.Yellow(e.Outcome)
	}
	fmt.Fprintf(w, "  %-9s %s (%s)\n", "next run", outcome, e.Decision)
	line("why", e.Reason)
	if e.Outcome == "narrowed" {
		line("units", fmt.Sprintf("%d run, %d left out", len(e.Units), e.Unaffected))
	}
	pass := "none recorded on this machine"
	if e.LastPass != "" {
		pass = cmp.Or(e.PassWhen, "?") + ", run " + e.LastPass
	}
	line("last pass", pass)
}

type codesDoc struct {
	Codes []errorClass `json:"codes"`
}

func explainCodes(w io.Writer, asJSON bool, classes []errorClass) error {
	if asJSON {
		return printJSON(w, codesDoc{Codes: classes})
	}
	return renderCodes(w, classes)
}

func explainCode(w io.Writer, asJSON bool, class errorClass) error {
	if asJSON {
		return printJSON(w, class)
	}
	return renderCodes(w, []errorClass{class})
}

func renderCodes(w io.Writer, classes []errorClass) error {
	for _, c := range classes {
		fmt.Fprintf(w, "%s  exit %d\n  %-5s %s\n  %-5s %s\n", c.Code, c.Exit, "cause", c.Cause, "fix", c.Fix)
	}
	return nil
}
