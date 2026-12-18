package ui

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

type insightItem struct {
	Finding
	Handoff *Handoff `json:"handoff,omitempty"`
}

type insightCounts struct {
	All     int `json:"all"`
	Open    int `json:"open"`
	Fixed   int `json:"fixed"`
	Ignored int `json:"ignored"`
}

type insightsDoc struct {
	WindowDays int           `json:"window_days"`
	Counts     insightCounts `json:"counts"`
	Findings   []insightItem `json:"findings"`
	Selected   int           `json:"selected"`
	Prompt     *Prompt       `json:"prompt,omitempty"`
	Branch     string        `json:"suggested_branch,omitempty"`
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func branchHint(f Finding) string {
	first, _, _ := strings.Cut(f.Subject, ", ")
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(short(first)), "-"), "-")
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	if slug == "" {
		slug = f.Kind
	}
	return "fix/" + strconv.Itoa(f.N) + "-" + slug
}

func handoffsByKey(state string) (map[string]Handoff, error) {
	list, err := Handoffs(state)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Handoff, len(list))
	for _, h := range list {
		out[h.Key] = h
	}
	return out, nil
}

func (a *App) insights(c *Corpus, r *http.Request) (any, error) {
	all, err := a.findingsOf(c)
	if err != nil {
		return nil, err
	}
	hand, err := handoffsByKey(a.src.State)
	if err != nil {
		return nil, err
	}
	d := insightsDoc{WindowDays: int(Window.Hours() / 24), Findings: []insightItem{}}
	d.Counts.All = len(all)
	for _, f := range all {
		switch f.State {
		case StateOpen:
			d.Counts.Open++
		case StateFixed:
			d.Counts.Fixed++
		case StateIgnored:
			d.Counts.Ignored++
		}
		it := insightItem{Finding: f}
		if h, ok := hand[f.Key]; ok {
			it.Handoff = &h
		}
		d.Findings = append(d.Findings, it)
	}
	want := 0
	if q := r.URL.Query().Get("n"); q != "" {
		if want, err = strconv.Atoi(q); err != nil {
			return nil, badRequestError("finding number")
		}
	}
	for _, f := range all {
		if f.N == want || (want == 0 && d.Selected == 0) {
			d.Selected = f.N
			p := PromptFor(f, c, a.src.Project)
			d.Prompt, d.Branch = &p, branchHint(f)
			if f.N == want {
				break
			}
		}
	}
	if want != 0 && d.Selected != want {
		return nil, errNotFound
	}
	return d, nil
}
