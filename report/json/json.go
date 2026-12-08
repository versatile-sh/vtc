// Package json renders runs, plans and comparisons as JSON for scripts and CI.
package json

import (
	"encoding/json"
	"io"
	"math"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

// Reporter implements port.Reporter with indented JSON.
type Reporter struct{}

type planStep struct {
	ID         string   `json:"id"`
	Run        []string `json:"run"`
	Needs      []string `json:"needs,omitempty"`
	Locks      []string `json:"locks,omitempty"`
	Isolate    string   `json:"isolate,omitempty"`
	SplitOf    string   `json:"split_of,omitempty"`
	EstimateMS int64    `json:"estimate_ms,omitempty"`
}

type planSplit struct {
	ID       string  `json:"id"`
	Splitter string  `json:"splitter"`
	Shards   int     `json:"shards"`
	MaxMS    int64   `json:"max_ms"`
	MinMS    int64   `json:"min_ms"`
	IdealMS  int64   `json:"ideal_ms"`
	MaxIdeal float64 `json:"max_ideal,omitempty"`
	Balanced bool    `json:"balanced"`
	Note     string  `json:"note,omitempty"`
}

type planShard struct {
	ID         string   `json:"id"`
	SplitOf    string   `json:"split_of"`
	EstimateMS int64    `json:"estimate_ms"`
	Units      []string `json:"units"`
}

type plan struct {
	Gate      string            `json:"gate"`
	Waves     [][]planStep      `json:"waves"`
	Splits    []planSplit       `json:"splits"`
	Shards    []planShard       `json:"shards"`
	Selection *schema.Selection `json:"selection,omitempty"`
}

type row struct {
	ID      string `json:"id"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

type comparison struct {
	A       string   `json:"a"`
	B       string   `json:"b"`
	Verdict string   `json:"verdict"`
	Steps   []row    `json:"steps"`
	Notes   []string `json:"notes,omitempty"`
}

type run struct {
	Dir string `json:"dir"`
	schema.Report
}

// Run writes the report with the path of its run folder.
func (Reporter) Run(w io.Writer, dir port.RunDir, r schema.Report) error {
	return write(w, run{Dir: dir.Path, Report: r})
}

// Plan writes the waves of a gate, the balance of each split step and, with --since, the selection.
func (Reporter) Plan(w io.Writer, v port.PlanView) error {
	p := plan{Gate: v.Gate, Waves: make([][]planStep, len(v.Waves)), Splits: []planSplit{}, Selection: v.Selection}
	for i, wave := range v.Waves {
		p.Waves[i] = []planStep{}
		for _, s := range wave.Steps {
			p.Waves[i] = append(p.Waves[i], planStep{ID: s.ID, Run: s.Run, Needs: s.Needs, Locks: s.Locks, Isolate: s.Isolate, SplitOf: s.SplitOf, EstimateMS: s.Estimate.Milliseconds()})
		}
	}
	for _, s := range v.Splits {
		p.Splits = append(p.Splits, planSplit{ID: s.ID, Splitter: s.Splitter, Shards: s.Shards, MaxMS: s.Max.Milliseconds(), MinMS: s.Min.Milliseconds(), IdealMS: s.Ideal.Milliseconds(), MaxIdeal: ratio(s.Max, s.Ideal), Balanced: s.Balanced, Note: s.Note})
	}
	p.Shards = []planShard{}
	for _, s := range v.Shards {
		p.Shards = append(p.Shards, planShard{ID: s.ID, SplitOf: s.SplitOf, EstimateMS: s.Estimate.Milliseconds(), Units: s.Units})
	}
	return write(w, p)
}

// Compare writes the verdict of each step and of the whole comparison.
func (Reporter) Compare(w io.Writer, c port.Comparison) error {
	out := comparison{A: c.A, B: c.B, Verdict: "SAME", Steps: []row{}, Notes: c.Notes}
	for _, r := range c.Rows {
		v := "SAME"
		if !r.Same {
			v = "DIFF"
			out.Verdict = "DIFF"
		}
		out.Steps = append(out.Steps, row{ID: r.ID, Verdict: v, Reason: r.Reason, Detail: r.Detail})
	}
	return write(w, out)
}

func write(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func ratio(a, b time.Duration) float64 {
	if b <= 0 {
		return 0
	}
	return math.Round(float64(a)/float64(b)*1000) / 1000
}
