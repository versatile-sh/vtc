package ui

import "net/http"

type shellDoc struct {
	Project  Project `json:"project"`
	Runs     int     `json:"runs"`
	Skipped  int     `json:"skipped"`
	Flaky    int     `json:"flaky"`
	Open     int     `json:"open_insights"`
	Latest   *Run    `json:"latest,omitempty"`
	Version  string  `json:"version"`
	Template string  `json:"template"`
}

func (a *App) shell(c *Corpus, _ *http.Request) (any, error) {
	d := shellDoc{Project: a.src.Project, Runs: len(c.Runs), Skipped: c.Skipped, Version: c.Version, Template: TemplateVersion}
	d.Flaky = len(a.FlakyTests())
	all, err := a.findingsOf(c)
	if err != nil {
		return nil, err
	}
	for _, f := range all {
		if f.State == StateOpen {
			d.Open++
		}
	}
	if r, ok := c.Latest(func(r Run) bool { return r.Branch == a.src.Project.DefaultBranch }); ok {
		d.Latest = &r
	} else if r, ok := c.Latest(nil); ok {
		d.Latest = &r
	}
	return d, nil
}
