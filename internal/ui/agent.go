package ui

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

const confirmNeeded = 5

type agentRow struct {
	Finding    int       `json:"finding"`
	Title      string    `json:"title"`
	Kind       string    `json:"kind"`
	Branch     string    `json:"branch"`
	State      string    `json:"state"`
	Note       string    `json:"note"`
	At         time.Time `json:"at"`
	BaselineMS int64     `json:"baseline_ms"`
	CheckRun   int       `json:"check_run"`
	Check      string    `json:"check"`
	Merged     bool      `json:"merged"`
	Confirming []int     `json:"confirming"`
}

type agentDoc struct {
	DefaultBranch string         `json:"default_branch"`
	Needed        int            `json:"needed"`
	Counts        map[string]int `json:"counts"`
	Handoffs      []agentRow     `json:"handoffs"`
}

func appears(f Finding, r Run) bool {
	for _, h := range r.Hints {
		if h.Kind+"\x00"+h.Subject == f.Key {
			return true
		}
	}
	for _, fl := range r.Flaky {
		if fl.Name == f.Subject {
			return true
		}
	}
	for _, sh := range r.Shards {
		for _, name := range sh.Failed {
			if name == f.Subject {
				return true
			}
		}
	}
	return false
}

func (a *App) agent(c *Corpus, r *http.Request) (any, error) {
	list, err := Handoffs(a.src.State)
	if err != nil {
		return nil, err
	}
	all, err := a.findingsOf(c)
	if err != nil {
		return nil, err
	}
	byKey := map[string]Finding{}
	for _, f := range all {
		byKey[f.Key] = f
	}
	def := a.src.Project.DefaultBranch
	d := agentDoc{DefaultBranch: def, Needed: confirmNeeded, Handoffs: []agentRow{},
		Counts: map[string]int{"all": 0, "sent": 0, "checking": 0, "merged": 0, "confirmed": 0, "failed": 0}}
	for i := len(list) - 1; i >= 0; i-- {
		h := list[i]
		f, known := byKey[h.Key]
		row := agentRow{Finding: h.Finding, Title: "Finding " + nstr(h.Finding), Kind: strings.SplitN(h.Key, "\x00", 2)[0], Branch: h.Branch,
			At: h.At, BaselineMS: h.BaselineMS, Confirming: []int{}}
		if known {
			row.Title, row.Kind = f.Title, f.Kind
		}
		row.State, row.Note = "sent", "Waiting for a run on "+branchOr(h.Branch)
		if br, ok := c.Latest(func(r Run) bool { return h.Branch != "" && r.Branch == h.Branch }); ok {
			row.CheckRun, row.Check = br.N, br.Status
			row.State, row.Note = "checking", "Branch run "+hashRun(br.N)+" "+br.Status+" in "+dur(br.WallMS)
			if br.Status == "failed" {
				row.State, row.Note = "failed", "Branch run "+hashRun(br.N)+" failed"
			}
			row.Merged = a.src.Git != nil && br.Commit != "" && a.src.Git.IsAncestor(r.Context(), br.Commit, def)
			if row.Merged && br.Status != "failed" {
				row.State, row.Note = "merged", "Merged into "+def+"; waiting for runs on it"
				for _, r := range c.Runs {
					if len(row.Confirming) == confirmNeeded {
						break
					}
					if r.Branch != def || !r.Start.After(br.End) || r.Status == "cancelled" {
						continue
					}
					if (known && !appears(f, r)) || (h.BaselineMS > 0 && r.WallMS <= h.BaselineMS) {
						row.Confirming = append(row.Confirming, r.N)
					}
				}
				if n := len(row.Confirming); n > 0 {
					row.Note = nstr(n) + " of " + nstr(confirmNeeded) + " runs on " + def + " confirm"
				}
				if len(row.Confirming) == confirmNeeded {
					row.State, row.Note = "confirmed", "Confirmed by "+nstr(confirmNeeded)+" runs on "+def
				}
			}
		}
		d.Counts["all"]++
		d.Counts[row.State]++
		d.Handoffs = append(d.Handoffs, row)
	}
	return d, nil
}

func nstr(n int) string { return strconv.Itoa(n) }

func hashRun(n int) string { return "#" + nstr(n) }

func branchOr(s string) string {
	if s == "" {
		return "a branch"
	}
	return s
}
