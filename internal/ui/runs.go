package ui

import (
	"net/http"
	"slices"
	"strconv"
	"time"
)

type runRow struct {
	N          int       `json:"n"`
	ID         string    `json:"id"`
	Branch     string    `json:"branch"`
	Commit     string    `json:"commit"`
	Dirty      bool      `json:"dirty"`
	Status     string    `json:"status"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	WallMS     int64     `json:"wall_ms"`
	PlanMS     int64     `json:"plan_ms"`
	Ratio      float64   `json:"max_mean"`
	LimitTest  string    `json:"limit_test,omitempty"`
	LimitStep  string    `json:"limit_step,omitempty"`
	Failed     int       `json:"failed"`
	Retried    int       `json:"retried"`
	Partial    string    `json:"partial,omitempty"`
	Shards     int       `json:"shards"`
	DefaultRun bool      `json:"default_branch"`
}

type runsDoc struct {
	Runs     []runRow `json:"runs"`
	Branches []string `json:"branches"`
	Total    int      `json:"total"`
	Default  string   `json:"default_branch"`
	Now      string   `json:"now"`
}

func slowest(r Run) (Shard, bool) {
	var best Shard
	ok := false
	for _, sh := range r.Shards {
		if !ok || sh.WallMS > best.WallMS {
			best, ok = sh, true
		}
	}
	return best, ok
}

func rowOf(r Run, def string) runRow {
	row := runRow{N: r.N, ID: r.ID, Branch: r.Branch, Commit: r.Commit, Dirty: r.Dirty, Status: r.Status, Start: r.Start, End: r.End,
		WallMS: r.WallMS, PlanMS: r.PlanMS, Shards: len(r.Shards), DefaultRun: r.Branch == def}
	var sum int64
	for _, sh := range r.Shards {
		sum += sh.WallMS
		row.Failed += len(sh.Failed)
		row.Retried += len(sh.Retried)
	}
	if sh, ok := slowest(r); ok && len(r.Shards) > 1 && sum > 0 {
		row.Ratio = float64(sh.WallMS) * float64(len(r.Shards)) / float64(sum)
		row.LimitTest, row.LimitStep = sh.TopUnit, sh.Step
	}
	switch {
	case r.Kind == "shard" && len(r.Shards) < r.ShardsOf:
		row.Partial = strconv.Itoa(len(r.Shards)) + "/" + strconv.Itoa(r.ShardsOf) + " shards"
	case r.Cache.Unaffected > 0:
		row.Partial = strconv.Itoa(r.Cache.Unaffected) + " " + plural(r.Cache.Unaffected, "step", "steps") + " unaffected"
	}
	return row
}

func (a *App) runs(c *Corpus, _ *http.Request) (any, error) {
	def := a.src.Project.DefaultBranch
	d := runsDoc{Runs: make([]runRow, 0, len(c.Runs)), Branches: []string{}, Total: len(c.Runs), Default: def, Now: a.now().UTC().Format(time.RFC3339)}
	for i := len(c.Runs) - 1; i >= 0; i-- {
		r := c.Runs[i]
		d.Runs = append(d.Runs, rowOf(r, def))
		if r.Branch != "" && !slices.Contains(d.Branches, r.Branch) {
			d.Branches = append(d.Branches, r.Branch)
		}
	}
	return d, nil
}
