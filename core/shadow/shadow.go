// Package shadow proves a selection against the full run of the same commit, step by step and test by test, and counts its streaks. Pure.
package shadow

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/core/compare"
	"github.com/versatile-sh/shinsoku/schema"
)

const listed = 5

// Side is one run of a shadow comparison: its step records and, per split step, the tests its results files hold.
type Side struct {
	Steps []schema.StepRun
	Tests map[string]compare.Group
}

// Compare gives the verdict of each step of sel: the selection agrees when every package and test it ran ended as in the full
// run and every failure of the full run was among them; a cancelled, timed-out, stopped or resultless side proves nothing.
func Compare(sel []schema.StepSelection, selected, full Side) []schema.ShadowStep {
	sp, fp := parts(selected.Steps), parts(full.Steps)
	out := make([]schema.ShadowStep, 0, len(sel))
	for _, d := range sel {
		s, f := sp[d.ID], fp[d.ID]
		row := schema.ShadowStep{ID: d.ID, Decision: d.Decision, SelectedStatus: status(s), FullStatus: status(f), Selector: d.Selector}
		row.Selected = ran(s)
		row.SavedMS = wall(f) - wall(s)
		row.Verdict, row.Reason = verdict(row, s, f, selected.Tests[d.ID], full.Tests[d.ID])
		out = append(out, row)
	}
	return out
}

// Disputed returns the ids of the steps the two sides disagree on: a miss or a differ.
func Disputed(steps []schema.ShadowStep) []string {
	var ids []string
	for _, s := range steps {
		if s.Verdict == schema.VerdictMiss || s.Verdict == schema.VerdictDiffer {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// Confirm folds the verdicts of a rerun into the first ones: a disagreement that does not come back is flaky.
func Confirm(first, again []schema.ShadowStep) []schema.ShadowStep {
	byID := make(map[string]schema.ShadowStep, len(again))
	for _, s := range again {
		byID[s.ID] = s
	}
	out := slices.Clone(first)
	for i, s := range out {
		r, ok := byID[s.ID]
		if !ok || (s.Verdict != schema.VerdictMiss && s.Verdict != schema.VerdictDiffer) {
			continue
		}
		if r.Verdict == schema.VerdictAgree {
			out[i].Verdict, out[i].Reason = schema.VerdictFlaky, s.Reason+"; the rerun of both sides agreed"
			continue
		}
		out[i].Reason = s.Reason + "; confirmed by a rerun"
	}
	return out
}

func verdict(row schema.ShadowStep, s, f []schema.StepRun, sel, full compare.Group) (string, string) {
	if why := unproven(s, f, sel, full); why != "" {
		return schema.VerdictUnproven, why
	}
	fullFailed, selFailed := failing(row.FullStatus), failing(row.SelectedStatus)
	outside, differ := diff(sel, full)
	switch {
	case fullFailed && !row.Selected:
		return schema.VerdictMiss, "failed in the full run, but the selection did not run it" + what(failed(full), f)
	case len(outside) > 0:
		return schema.VerdictMiss, "failed in the full run outside the selection: " + names(outside)
	case selFailed && !fullFailed:
		return schema.VerdictDiffer, "failed in the selection, passed in the full run" + what(failed(sel), s)
	case fullFailed && !selFailed:
		return schema.VerdictDiffer, "failed in the full run, passed in the selection" + what(failed(full), f)
	case len(differ) > 0:
		return schema.VerdictDiffer, "the results differ: " + names(differ)
	case row.Selected && len(s) == 1 && len(f) == 1 && s[0].Splitter == "" && s[0].ExitCode != f[0].ExitCode:
		return schema.VerdictDiffer, fmt.Sprintf("exit %d in the selection, %d in the full run", s[0].ExitCode, f[0].ExitCode)
	}
	return schema.VerdictAgree, ""
}

func unproven(s, f []schema.StepRun, sel, full compare.Group) string {
	var why []string
	for _, side := range []struct {
		name    string
		parts   []schema.StepRun
		missing []string
	}{{"the selection", s, sel.Missing}, {"the full run", f, full.Missing}} {
		for _, p := range side.parts {
			if r := compare.NotComparable(p); r != "" {
				why = append(why, fmt.Sprintf("%s %s in %s", p.ID, r, side.name))
				continue
			}
			if slices.Contains(side.missing, p.ID) && (p.Status == schema.StatusPassed || p.Status == schema.StatusFailed) {
				why = append(why, fmt.Sprintf("%s left no test results in %s", p.ID, side.name))
			}
		}
	}
	if len(why) == 0 {
		return ""
	}
	return "not comparable: " + strings.Join(why, ", ")
}

func bad(result string) bool {
	return result == "fail" || result == "build-failed"
}

func diff(sel, full compare.Group) (outside, differ []string) {
	sp, fp := compare.Packages(sel.Packages), compare.Packages(full.Packages)
	for _, name := range slices.Sorted(maps.Keys(fp)) {
		r, ok := sp[name]
		switch {
		case !ok && bad(fp[name]):
			outside = append(outside, name)
		case ok && r != fp[name]:
			differ = append(differ, fmt.Sprintf("package %s %s vs %s", name, r, fp[name]))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(sp)) {
		if _, ok := fp[name]; !ok {
			differ = append(differ, "package "+name+" ran only in the selection")
		}
	}
	sr, fr := results(sel), results(full)
	pkgOf := map[string]string{}
	for _, t := range slices.Concat(full.Tests, sel.Tests) {
		if t.Package != "" {
			pkgOf[t.Name] = t.Package
		}
	}
	for _, name := range slices.Sorted(maps.Keys(fr)) {
		got, ok := sr[name]
		_, pkgRan := sp[pkgOf[name]]
		switch {
		case ok && !slices.Equal(got, fr[name]):
			differ = append(differ, fmt.Sprintf("%s %s vs %s", name, strings.Join(got, ","), strings.Join(fr[name], ",")))
		case ok:
		case pkgRan:
			differ = append(differ, name+" ran only in the full run")
		case slices.Contains(fr[name], "fail"):
			outside = append(outside, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(sr)) {
		if _, ok := fr[name]; !ok {
			differ = append(differ, name+" ran only in the selection")
		}
	}
	return outside, differ
}

func what(tests []string, parts []schema.StepRun) string {
	if len(tests) > 0 {
		return " (" + names(tests) + ")"
	}
	var ids []string
	for _, p := range parts {
		if failing(p.Status) {
			ids = append(ids, p.ID+": "+p.Reason)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return " (" + names(ids) + ")"
}

func parts(steps []schema.StepRun) map[string][]schema.StepRun {
	out := map[string][]schema.StepRun{}
	for _, s := range steps {
		key := s.ID
		if s.SplitOf != "" {
			key = s.SplitOf
		}
		out[key] = append(out[key], s)
	}
	return out
}

func status(ps []schema.StepRun) schema.Status {
	if len(ps) == 0 {
		return schema.StatusUnaffected
	}
	out := schema.StatusPassed
	skipped, unaffected := 0, 0
	for _, p := range ps {
		switch p.Status {
		case schema.StatusPassed:
		case schema.StatusSkipped:
			skipped++
		case schema.StatusUnaffected:
			unaffected++
		default:
			out = schema.StatusFailed
		}
	}
	switch {
	case out == schema.StatusFailed:
		return out
	case unaffected == len(ps):
		return schema.StatusUnaffected
	case skipped > 0:
		return schema.StatusSkipped
	}
	return out
}

func ran(ps []schema.StepRun) bool {
	return slices.ContainsFunc(ps, func(p schema.StepRun) bool {
		return p.Status != schema.StatusUnaffected && p.Status != schema.StatusSkipped
	})
}

func failing(s schema.Status) bool {
	return s == schema.StatusFailed
}

func wall(ps []schema.StepRun) int64 {
	var sum int64
	for _, p := range ps {
		sum += p.WallMS
	}
	return sum
}

func failed(g compare.Group) []string {
	var out []string
	for _, t := range g.Tests {
		if t.Result == "fail" && !slices.Contains(out, t.Name) {
			out = append(out, t.Name)
		}
	}
	slices.Sort(out)
	return out
}

func results(g compare.Group) map[string][]string {
	out := map[string][]string{}
	for _, t := range g.Tests {
		out[t.Name] = append(out[t.Name], t.Result)
	}
	for _, r := range out {
		slices.Sort(r)
	}
	return out
}

func names(list []string) string {
	if len(list) <= listed {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(list[:listed], ", "), len(list)-listed)
}
