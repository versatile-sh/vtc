// Package json renders runs, plans and comparisons as JSON for scripts and CI.
package json

import (
	"encoding/json"
	"io"

	"github.com/versatile-sh/gate-engine/port"
	"github.com/versatile-sh/gate-engine/schema"
)

// Reporter implements port.Reporter with indented JSON.
type Reporter struct{}

type planStep struct {
	ID    string   `json:"id"`
	Needs []string `json:"needs,omitempty"`
	Locks []string `json:"locks,omitempty"`
}

type plan struct {
	Gate  string       `json:"gate"`
	Waves [][]planStep `json:"waves"`
}

type row struct {
	ID      string `json:"id"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason,omitempty"`
}

type comparison struct {
	A       string `json:"a"`
	B       string `json:"b"`
	Verdict string `json:"verdict"`
	Steps   []row  `json:"steps"`
}

type run struct {
	Dir string `json:"dir"`
	schema.Report
}

// Run writes the report with the path of its run folder.
func (Reporter) Run(w io.Writer, dir port.RunDir, r schema.Report) error {
	return write(w, run{Dir: dir.Path, Report: r})
}

// Plan writes the waves of a gate.
func (Reporter) Plan(w io.Writer, gate string, waves []port.Wave) error {
	p := plan{Gate: gate, Waves: make([][]planStep, len(waves))}
	for i, wave := range waves {
		p.Waves[i] = []planStep{}
		for _, s := range wave.Steps {
			p.Waves[i] = append(p.Waves[i], planStep{ID: s.ID, Needs: s.Needs, Locks: s.Locks})
		}
	}
	return write(w, p)
}

// Compare writes the verdict of each step and of the whole comparison.
func (Reporter) Compare(w io.Writer, c port.Comparison) error {
	out := comparison{A: c.A, B: c.B, Verdict: "SAME", Steps: []row{}}
	for _, r := range c.Rows {
		v := "SAME"
		if !r.Same {
			v = "DIFF"
			out.Verdict = "DIFF"
		}
		out.Steps = append(out.Steps, row{ID: r.ID, Verdict: v, Reason: r.Reason})
	}
	return write(w, out)
}

func write(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
