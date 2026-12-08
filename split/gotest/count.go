package gotest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/balance"
)

func (g *Go) planCount(ctx context.Context, opts Options, tmpl string, pkgs []string) (Plan, error) {
	if opts.Target != 0 || opts.Overhead < 0 {
		return Plan{}, fmt.Errorf("%w: set exactly one of target and count, and no negative overhead", ErrInvalidInput)
	}
	plan := Plan{Dir: opts.Dir, Patterns: slices.Clone(opts.Patterns), Listing: Listing{Packages: slices.Clone(pkgs), Tests: map[string][]string{}}}
	in := AssignInput{Packages: pkgs, Times: opts.Times, Count: opts.Count, Overhead: opts.Overhead}
	if opts.CutTests {
		in.Tests = map[string][]string{}
		for _, p := range newModel(in).heavy(opts.Times) {
			tests, note, err := g.listTests(ctx, opts.Dir, p)
			if note != "" {
				plan.Notes = append(plan.Notes, p+": "+note)
			}
			if err == nil {
				in.Tests[p] = tests
			}
		}
	}
	a, err := Assign(in)
	if err != nil {
		return Plan{}, fmt.Errorf("balance packages: %w", err)
	}
	full := slices.DeleteFunc(slices.Clone(a.Bins), func(b Bin) bool { return len(b.Calls) == 0 })
	plan.Bins, plan.Ideal, plan.Cut, plan.Unsplit = len(full), a.Ideal, a.Cut, a.Unsplit
	for _, p := range a.Cut {
		plan.Listing.Tests[p] = slices.Clone(in.Tests[p])
	}
	if len(full) < opts.Count {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%d shards, not the %d asked: no package left to cut by test", len(full), opts.Count))
	}
	skipAt := skipBuckets(full)
	costs := make([]time.Duration, len(full))
	for i, b := range full {
		costs[i] = b.Cost
		for _, c := range b.Calls {
			sh := Shard{Packages: c.Packages, Tests: c.Tests, Cost: c.Cost, Bin: i}
			if c.Tests != nil {
				pkg := c.Packages[0]
				if skipAt[pkg] == i {
					sh.Skip = RunPattern(others(plan.Listing.Tests[pkg], c.Tests))
				} else {
					sh.Run = RunPattern(c.Tests)
				}
			}
			sh.Command = render(tmpl, sh, opts)
			plan.Shards = append(plan.Shards, sh)
		}
	}
	plan.Quality = balance.Measure(costs)
	return plan, nil
}

func (m *model) heavy(t Times) []string {
	var total time.Duration
	for _, p := range m.pkgs {
		total += m.o + m.cost[p]
	}
	ideal := total / time.Duration(m.k)
	var out []string
	for _, p := range m.pkgs {
		if m.o+m.cost[p] > ideal && len(t.Tests[p]) >= 2 {
			out = append(out, p)
		}
	}
	return out
}

func skipBuckets(bins []Bin) map[string]int {
	at, size := map[string]int{}, map[string]int{}
	for i, b := range bins {
		for _, c := range b.Calls {
			if c.Tests == nil {
				continue
			}
			p := c.Packages[0]
			if _, seen := at[p]; !seen || len(c.Tests) > size[p] {
				at[p], size[p] = i, len(c.Tests)
			}
		}
	}
	return at
}

func others(all, mine []string) []string {
	var out []string
	for _, name := range all {
		if !slices.Contains(mine, name) {
			out = append(out, name)
		}
	}
	return out
}

// Commands joins the commands of one bin into one shell command whose stream goes once to redirect and whose exit
// status is the last non-zero status of its commands, so every command runs even when one fails.
func Commands(cmds []string, redirect string) string {
	if len(cmds) == 1 {
		return cmds[0]
	}
	var b strings.Builder
	b.WriteString("{ s=0; ")
	for _, c := range cmds {
		b.WriteString(strings.TrimSuffix(c, redirect))
		b.WriteString(" || s=$?; ")
	}
	b.WriteString("exit $s; }")
	b.WriteString(redirect)
	return b.String()
}
