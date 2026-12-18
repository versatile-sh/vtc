package ui

import (
	"net/http"
	"strings"
)

type setupCheck struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	State string `json:"state"`
	Text  string `json:"text"`
}

type setupDoc struct {
	Checks  []setupCheck `json:"checks"`
	Gates   []string     `json:"gates"`
	Root    string       `json:"runs_dir"`
	State   string       `json:"state_dir"`
	Project Project      `json:"project"`
}

func (a *App) setup(c *Corpus, _ *http.Request) (any, error) {
	p := a.src.Project
	d := setupDoc{Checks: []setupCheck{}, Gates: append([]string{}, p.Gates...), Root: a.src.Root, State: a.src.State, Project: p}
	add := func(id, label, state, text string) { d.Checks = append(d.Checks, setupCheck{id, label, state, text}) }

	if p.Config != "" {
		text := "Found " + p.Config + "."
		if len(p.Gates) > 0 {
			text += " Gates: " + strings.Join(p.Gates, ", ") + "."
		}
		add("config", "Config file", "ok", text)
	} else {
		add("config", "Config file", "warn", "No vtc config file found. vtc runs with its defaults and has no named gates.")
	}

	if p.DefaultBranch != "" {
		text := "Default branch is " + p.DefaultBranch + "."
		if p.Branch != "" {
			text += " Now on " + p.Branch + "."
		}
		add("git", "Git repository", "ok", text)
	} else {
		add("git", "Git repository", "warn", "No git repository or default branch found. Runs carry no branch or commit.")
	}

	records, withBranch := 0, 0
	for _, r := range c.Runs {
		records += len(r.Records)
		if r.Branch != "" {
			withBranch++
		}
	}
	if len(c.Runs) == 0 {
		add("records", "Run records", "warn", "No run records in "+a.src.Root+". Record one with the command below.")
	} else {
		newest := c.Runs[len(c.Runs)-1]
		text := nstr(records) + " " + plural(records, "record", "records") + " in " + nstr(len(c.Runs)) + " " + plural(len(c.Runs), "run", "runs") + "; newest is #" + nstr(newest.N) + " on " + startedAt(newest) + "."
		if c.Skipped > 0 {
			text += " " + nstr(c.Skipped) + " unreadable " + plural(c.Skipped, "record was", "records were") + " skipped."
		}
		add("records", "Run records", "ok", text)
		if withBranch == 0 {
			add("branches", "Records with a branch", "warn", "No record names a branch. Run vtc from a branch so pull requests and handoffs can find its runs.")
		} else {
			add("branches", "Records with a branch", "ok", nstr(withBranch)+" of "+nstr(len(c.Runs))+" runs name a branch.")
		}
	}

	if a.src.Flaky == nil {
		add("flaky", "Flaky source", "warn", "vtc flaky is not wired to this server, so findings cannot tell flaky tests apart.")
	} else if _, err := a.src.Flaky(); err != nil {
		add("flaky", "Flaky source", "warn", "vtc flaky could not read its history: "+err.Error())
	} else {
		n := len(a.FlakyTests())
		add("flaky", "Flaky source", "ok", "vtc flaky reports "+nstr(n)+" "+plural(n, "test", "tests")+".")
	}
	return d, nil
}

func startedAt(r Run) string { return r.Start.UTC().Format("Jan 2, 15:04 UTC") }
