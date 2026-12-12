package app

import (
	"context"
	"io"
	"slices"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/ci"
)

type checkShardDoc struct {
	Shard      int    `json:"shard"`
	State      string `json:"state"`
	Empty      bool   `json:"empty"`
	WallMS     int64  `json:"wall_ms"`
	EstimateMS int64  `json:"estimate_ms"`
}

type checkDoc struct {
	Schema   string          `json:"schema"`
	Task     string          `json:"task"`
	Verdict  string          `json:"verdict"`
	Summary  string          `json:"summary"`
	Complete bool            `json:"complete"`
	Passed   bool            `json:"passed"`
	Planned  int             `json:"planned_shards"`
	Shards   []checkShardDoc `json:"shards"`
	Retried  []int           `json:"retried"`
	Missing  []string        `json:"missing"`
	Problems []string        `json:"problems"`
}

func newCheckDoc(p ci.Plan, shards []shardFiles, v ci.Verdict) checkDoc {
	d := checkDoc{Schema: "shinsoku.check/1", Task: p.Task, Verdict: "fail", Summary: verdictWord(p, v), Complete: v.Complete, Passed: v.Passed,
		Planned: len(p.Shards), Shards: []checkShardDoc{}, Retried: nonNil(v.Retried), Missing: nonNil(v.Missing), Problems: nonNil(v.Problems)}
	if v.OK() {
		d.Verdict = "pass"
		if p.Selection != nil && p.Selection.Empty {
			d.Verdict = "nothing-selected"
		}
	}
	for _, s := range shards {
		i := s.rec.Shard
		state := "pass"
		switch {
		case slices.Contains(v.Failed, i):
			state = "fail"
		case slices.Contains(v.Flaky, i):
			state = "flaky-pass"
		}
		empty := i >= 0 && i < len(p.Shards) && len(p.Shards[i].Units) == 0
		d.Shards = append(d.Shards, checkShardDoc{Shard: i, State: state, Empty: empty, WallMS: s.rec.WallMS, EstimateMS: estimate(p, i)})
	}
	return d
}

type verifyStepDoc struct {
	ID       string `json:"id"`
	OK       bool   `json:"ok"`
	Splitter string `json:"splitter"`
	Shards   int    `json:"shards,omitempty"`
	Error    string `json:"error,omitempty"`
}

type verifyDoc struct {
	Schema  string          `json:"schema"`
	Gate    string          `json:"gate"`
	Verdict string          `json:"verdict"`
	Steps   []verifyStepDoc `json:"steps"`
}

type inputsDoc struct {
	Schema string   `json:"schema"`
	Task   string   `json:"task"`
	Files  []string `json:"files"`
	Env    []string `json:"env"`
	Hash   string   `json:"hash,omitempty"`
}

func newInputsDoc(task string, set inputSet, hash string) inputsDoc {
	d := inputsDoc{Schema: "shinsoku.inputs/1", Task: task, Files: make([]string, len(set.files)), Env: nonNil(set.envNames()), Hash: hash}
	for i, f := range set.files {
		d.Files[i] = f.Path
	}
	return d
}

type shardPlanShardDoc struct {
	Index      int   `json:"index"`
	Units      int   `json:"units"`
	EstimateMS int64 `json:"estimate_ms"`
}

type shardPlanDoc struct {
	Schema  string              `json:"schema"`
	Task    string              `json:"task"`
	File    string              `json:"file"`
	Times   string              `json:"times"`
	Summary string              `json:"summary"`
	Shards  []shardPlanShardDoc `json:"shards"`
}

func newShardPlanDoc(task, file, times string, p ci.Plan) shardPlanDoc {
	d := shardPlanDoc{Schema: "shinsoku.shardplan/1", Task: task, File: file, Times: times, Summary: p.Summary(), Shards: make([]shardPlanShardDoc, len(p.Shards))}
	for i, s := range p.Shards {
		d.Shards[i] = shardPlanShardDoc{Index: s.Index, Units: len(s.Units), EstimateMS: s.EstimateMS}
	}
	return d
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func verifyJSON(ctx context.Context, env Env, gate string, steps []port.Step, jobs int, stdout io.Writer) error {
	d := verifyDoc{Schema: "shinsoku.verify/1", Gate: gate, Verdict: "ok", Steps: []verifyStepDoc{}}
	for _, s := range steps {
		row := verifyStepDoc{ID: s.ID, OK: true, Splitter: s.Split.By}
		n, err := verifyStep(ctx, env, s, jobs, io.Discard)
		if err != nil {
			row.OK, row.Error, d.Verdict = false, err.Error(), "fail"
		}
		row.Shards = n
		d.Steps = append(d.Steps, row)
	}
	if err := printJSON(stdout, d); err != nil {
		return err
	}
	if d.Verdict != "ok" {
		return errFailed
	}
	return nil
}
