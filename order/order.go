// Package order ranks the steps and shards of a run by what failed in the recent run records, so the work most likely to be red starts first.
// It only orders: the set of work a run does never depends on it.
package order

import (
	"cmp"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/runrec"
	"github.com/versatile-sh/shinsoku/schema"
)

// Window is how many recent records of the gate count; the newest weighs Window, the oldest 1.
const Window = 10

const failedUnit = "fail"

// History is what the recent records say failed: steps by id and packages by import path, each with a weight that falls with age.
type History struct {
	steps map[string]int
	units map[string]int
}

// FromRecords reads records, newest first, and keeps the failures of the runs of gate; a record of another gate or of a CI shard counts for nothing.
func FromRecords(records []runrec.Record, gate string) History {
	h := History{steps: map[string]int{}, units: map[string]int{}}
	seen := 0
	for _, r := range records {
		if r.Gate != gate || r.Kind != runrec.KindRun {
			continue
		}
		if seen == Window {
			break
		}
		weight := Window - seen
		seen++
		for _, s := range r.Steps {
			if s.Status == string(schema.StatusFailed) || s.Status == string(schema.StatusTimedOut) {
				h.steps[cmp.Or(s.SplitOf, s.ID)] += weight
			}
		}
		for _, u := range r.Packages {
			if u.Outcome == failedUnit {
				h.units[cmp.Or(u.Package, u.Name)] += weight
			}
		}
		for _, u := range r.Tests {
			if u.Outcome == failedUnit {
				h.units[cmp.Or(u.Package, u.Name)] += weight
			}
		}
	}
	return h
}

// Empty reports whether no failure was recorded, in which case the order of a run is the plan's.
func (h History) Empty() bool { return len(h.steps) == 0 && len(h.units) == 0 }

// Score is the failure weight of a step or shard: its step's own, plus that of every failed package its command names. Higher runs first.
func (h History) Score(s port.Step) int {
	score := h.steps[cmp.Or(s.SplitOf, s.ID)]
	if len(h.units) == 0 {
		return score
	}
	named := map[string]bool{}
	for _, command := range s.Run {
		for _, word := range strings.Fields(command) {
			word = strings.Trim(word, "'\"")
			if w, ok := h.units[word]; ok && !named[word] {
				named[word] = true
				score += w
			}
		}
	}
	return score
}
