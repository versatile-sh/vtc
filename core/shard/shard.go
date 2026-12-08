// Package shard expands the split steps of a gate into their shards, or into their unsplit form for a reference run. Pure.
package shard

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/port"
)

// Steps returns the split steps of g, in file order.
func Steps(g port.Gate) []port.Step {
	var out []port.Step
	for _, s := range g.Steps {
		if s.Split != nil {
			out = append(out, s)
		}
	}
	return out
}

// ID names shard i, counted from zero, of n shards of step: test#01, zero padded to at least two digits.
func ID(step string, i, n int) string {
	width := max(2, len(fmt.Sprint(n)))
	return fmt.Sprintf("%s#%0*d", step, width, i+1)
}

// Of returns the shards of one split step for plan p, with its summary: each shard inherits dir, env, needs,
// locks, timeout and isolate; the minimum estimate ignores shards estimated at zero, such as remainders.
func Of(s port.Step, p port.SplitPlan) ([]port.Step, port.SplitSummary) {
	sum := port.SplitSummary{ID: s.ID, Splitter: s.Split.By, Shards: len(p.Shards), Balanced: p.Balanced, Note: p.Note}
	out := make([]port.Step, 0, len(p.Shards))
	var total time.Duration
	for i, sh := range p.Shards {
		total += sh.Estimate
		out = append(out, port.Step{
			ID: ID(s.ID, i, len(p.Shards)), Run: slices.Clone(sh.Run), Dir: s.Dir, Env: s.Env, Needs: slices.Clone(s.Needs), Locks: slices.Clone(s.Locks),
			Timeout: s.Timeout, Isolate: s.Isolate, SplitOf: s.ID, Splitter: s.Split.By, Estimate: sh.Estimate,
		})
		sum.Max = max(sum.Max, sh.Estimate)
		if sh.Estimate > 0 && (sum.Min == 0 || sh.Estimate < sum.Min) {
			sum.Min = sh.Estimate
		}
	}
	if len(p.Shards) > 0 {
		sum.Ideal = total / time.Duration(len(p.Shards))
	}
	if len(s.Locks) > 0 && len(p.Shards) > 1 {
		sum.Note = join(sum.Note, fmt.Sprintf("its shards share the lock %s and run one at a time", strings.Join(s.Locks, ",")))
	}
	return out, sum
}

// Expand replaces each split step with the shards of its plan, keyed by step id; a need on it becomes a need on every shard.
// The result is validated.
func Expand(g port.Gate, plans map[string]port.SplitPlan) (port.Gate, []port.SplitSummary, error) {
	ids := map[string][]string{}
	var summaries []port.SplitSummary
	out := port.Gate{Name: g.Name}
	for _, s := range g.Steps {
		if s.Split == nil {
			out.Steps = append(out.Steps, s)
			continue
		}
		p, ok := plans[s.ID]
		if !ok || len(p.Shards) == 0 {
			return port.Gate{}, nil, plan.Error(fmt.Sprintf("gate %q, step %q has no shards (fix: check the split options of the step)", g.Name, s.ID))
		}
		shards, sum := Of(s, p)
		for _, sh := range shards {
			ids[s.ID] = append(ids[s.ID], sh.ID)
		}
		out.Steps = append(out.Steps, shards...)
		summaries = append(summaries, sum)
	}
	for i := range out.Steps {
		out.Steps[i].Needs = fanIn(out.Steps[i].Needs, ids)
	}
	if err := plan.Validate(out); err != nil {
		return port.Gate{}, nil, err
	}
	return out, summaries, nil
}

// Whole replaces the commands of each split step with its unsplit form, keyed by step id, and marks it for its splitter.
func Whole(g port.Gate, wholes map[string][]string) port.Gate {
	out := port.Gate{Name: g.Name, Steps: slices.Clone(g.Steps)}
	for i, s := range out.Steps {
		if s.Split == nil {
			continue
		}
		out.Steps[i].Run = slices.Clone(wholes[s.ID])
		out.Steps[i].SplitOf, out.Steps[i].Splitter, out.Steps[i].Split = s.ID, s.Split.By, nil
	}
	return out
}

func fanIn(needs []string, ids map[string][]string) []string {
	if len(needs) == 0 {
		return needs
	}
	var out []string
	for _, n := range needs {
		if shards, ok := ids[n]; ok {
			out = append(out, shards...)
			continue
		}
		out = append(out, n)
	}
	return out
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
