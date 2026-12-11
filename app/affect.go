package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/versatile-sh/shinsoku/core/affect"
	"github.com/versatile-sh/shinsoku/core/shadow"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/store/fs"
)

const stateDir = ".shinsoku"

type stepValidator interface {
	Validate(step port.Step) error
}

type selected struct {
	gate      port.Gate
	skipped   []port.Step
	only      map[string][]string
	onlyTests map[string]map[string][]string
	changed   []string
	selection *schema.Selection
	whole     []filterLine
}

func (env Env) ledger() fs.Ledger {
	return fs.Ledger{Path: filepath.Join(env.Dir, stateDir, "shadow", "ledger.jsonl")}
}

func selectSteps(ctx context.Context, env Env, g port.Gate, since string, force bool) (selected, error) {
	if _, err := validateSplits(ctx, env, g); err != nil {
		return selected{}, err
	}
	for _, s := range g.Steps {
		if s.Select == nil {
			continue
		}
		sel, err := env.Registry.selector(s.Select.By)
		if err != nil {
			return selected{}, err
		}
		if v, ok := sel.(stepValidator); ok {
			if err := v.Validate(s); err != nil {
				return selected{}, err
			}
		}
	}
	ch, err := env.Registry.Repo.Changes(ctx, env.Dir, since)
	if err != nil {
		return selected{}, err
	}
	files := make([]string, 0, len(ch.Files))
	for _, f := range ch.Files {
		if f != stateDir && !strings.HasPrefix(f, stateDir+"/") {
			files = append(files, f)
		}
	}
	ch.Files = files
	var invalid error
	pending := map[string]map[string][]string{}
	ask := func(step port.Step, changed []string) port.Selection {
		sel := env.Registry.Selectors[step.Select.By]
		answer, err := sel.Select(ctx, port.SelectRequest{Step: step, Root: env.Dir, Changed: changed, Base: ch.Base})
		switch {
		case errors.Is(err, port.ErrInvalid):
			invalid = err
			return port.Selection{All: true, Reason: err.Error()}
		case err != nil:
			return port.Selection{All: true, Reason: "the selector failed: " + err.Error()}
		}
		if len(answer.Tests) > 0 {
			pending[step.ID] = answer.Tests
		}
		return answer
	}
	decisions, all, err := affect.Decide(g, ch, ask)
	if err != nil {
		return selected{}, err
	}
	if invalid != nil {
		return selected{}, invalid
	}
	entries, err := env.ledger().Load()
	if err != nil {
		return selected{}, err
	}
	affect.Trust(decisions, shadow.StreaksOf(entries, g.Name, selectorsOf(g)), g.Trust, force)
	affect.Needs(g, decisions)
	out, skipped, only := affect.Apply(g, decisions)
	return selected{
		gate: out, skipped: skipped, only: only, onlyTests: narrowedTests(only, pending), changed: files,
		selection: &schema.Selection{Since: since, Base: ch.Base, Changed: len(files), ChangedHash: affect.Hash(files), All: all, Forced: force, Trust: g.Trust, Steps: decisions},
	}, nil
}

func selectorsOf(g port.Gate) map[string]string {
	out := make(map[string]string, len(g.Steps))
	for _, s := range g.Steps {
		out[s.ID] = affect.OwnSelector(s)
	}
	return out
}

func narrowedTests(only map[string][]string, pending map[string]map[string][]string) map[string]map[string][]string {
	out := map[string]map[string][]string{}
	for id, units := range only {
		tests := map[string][]string{}
		for _, u := range units {
			if names, ok := pending[id][u]; ok {
				tests[u] = names
			}
		}
		if len(tests) > 0 {
			out[id] = tests
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s selected) unaffected() []schema.StepRun {
	rules := map[string]string{}
	for _, d := range s.selection.Steps {
		rules[d.ID] = d.Rule
	}
	out := make([]schema.StepRun, 0, len(s.skipped))
	for _, st := range s.skipped {
		out = append(out, schema.StepRun{ID: st.ID, Run: st.Run, Dir: st.Dir, Needs: st.Needs, Locks: st.Locks, Isolate: st.Isolate, Status: schema.StatusUnaffected, Reason: rules[st.ID], ExitCode: schema.NoExit})
	}
	return out
}

func printSelection(live io.Writer, sel *schema.Selection) {
	if sel == nil {
		return
	}
	fmt.Fprintf(live, "since %s: %s changed", sel.Since, plural(sel.Changed, "file"))
	if sel.Base != "" {
		fmt.Fprintf(live, " from merge base %s", short(sel.Base))
	}
	fmt.Fprintln(live)
	if sel.All != "" {
		fmt.Fprintf(live, "every step is affected: %s\n", sel.All)
	}
	if sel.Forced {
		fmt.Fprintln(live, "selection forced: trust is not checked")
	}
	for _, d := range sel.Steps {
		if d.Decision == schema.DecisionAffected && sel.All != "" {
			continue
		}
		fmt.Fprintf(live, "%-10s %s  %s\n", d.Decision, d.ID, d.Rule)
		if d.Decision == schema.DecisionNarrowed && len(d.Unaffected) > 0 {
			fmt.Fprintf(live, "%-10s %s  %s\n", schema.DecisionUnaffected, d.ID, strings.Join(d.Unaffected, " "))
		}
	}
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func ordered(order []string, records ...[]schema.StepRun) []schema.StepRun {
	var out []schema.StepRun
	for _, id := range order {
		for _, rs := range records {
			for _, r := range rs {
				if r.ID == id || r.SplitOf == id {
					out = append(out, r)
				}
			}
		}
	}
	return out
}

func ids(g port.Gate) []string {
	out := make([]string, len(g.Steps))
	for i, s := range g.Steps {
		out[i] = s.ID
	}
	return out
}
