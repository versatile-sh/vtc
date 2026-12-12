package affect

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	shinsoku "github.com/versatile-sh/shinsoku"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

// DefaultAlways are the files that reach every step whatever the gate says: the configuration, the task runners and the tool versions.
var DefaultAlways = []string{
	"shinsoku.yml", "mise.toml", ".mise.toml", "mise.*.toml", ".mise.*.toml", "mise/**", ".mise/**",
	".config/mise.toml", ".config/mise/**", ".tool-versions",
	"Makefile", "GNUmakefile", "makefile", "justfile", ".justfile", "Justfile", "Taskfile.yml", "Taskfile.yaml",
}

// CoverageSuffix turns the name of a splitter into the name of the selector that picks its units by recorded coverage.
const CoverageSuffix = "-coverage"

// OwnSelector is the selector a step's streak belongs to when that selector earns trust of its own, "" for the ones that share the
// history recorded before selectors were named in the ledger; the vxc engine of gotest carries its module version, so a new one resets the streak, and a step the vxc engine did not answer is recorded under no selector.
func OwnSelector(s port.Step) string {
	switch {
	case s.Select == nil:
		return ""
	case strings.HasSuffix(s.Select.By, CoverageSuffix):
		return s.Select.By
	case s.Select.By == gotestSelector && engineOf(s) != golistEngine:
		return gotestSelector + "/vxc " + vxcVersion()
	}
	return ""
}

const (
	gotestSelector = "gotest"
	golistEngine   = "golist"
	vxcModule      = "github.com/versatile-sh/vxc/test"
)

func engineOf(s port.Step) string {
	if v := s.Select.Options["engine"]; len(v) == 1 {
		return v[0]
	}
	return "vxc"
}

func vxcVersion() string {
	return shinsoku.ModuleVersion(vxcModule)
}

// Ask asks the selector of step which of its units the files reach.
type Ask func(step port.Step, files []string) port.Selection

// Decide returns the decision for every step of g, in file order, and what made every step affected, empty when nothing did.
func Decide(g port.Gate, ch port.Changes, ask Ask) ([]schema.StepSelection, string, error) {
	always, err := Compile(append(slices.Clone(DefaultAlways), g.Always...))
	if err != nil {
		return nil, "", err
	}
	all := ""
	if ch.Unknown != "" {
		all = "changed files unknown: " + ch.Unknown
	}
	for _, f := range ch.Files {
		if all != "" {
			break
		}
		if ok, by := always.Match(f); ok {
			all = fmt.Sprintf("always: %q matched %s", by, f)
		}
	}
	out := make([]schema.StepSelection, 0, len(g.Steps))
	for _, s := range g.Steps {
		if all != "" {
			out = append(out, schema.StepSelection{ID: s.ID, Decision: schema.DecisionAffected, Rule: all})
			continue
		}
		d, err := decide(s, ch.Files, ask)
		if err != nil {
			return nil, "", err
		}
		out = append(out, d)
	}
	return out, all, nil
}

func decide(s port.Step, files []string, ask Ask) (schema.StepSelection, error) {
	d := schema.StepSelection{ID: s.ID, Decision: schema.DecisionAffected, Selector: OwnSelector(s)}
	if len(s.Inputs) == 0 && s.Select == nil {
		d.Rule = "no inputs and no select, so always affected"
		return d, nil
	}
	reached := files
	if len(s.Inputs) > 0 {
		p, err := Compile(s.Inputs)
		if err != nil {
			return d, fmt.Errorf("step %q inputs: %w", s.ID, err)
		}
		reached = nil
		first := ""
		for _, f := range files {
			if ok, by := p.Match(f); ok {
				if first == "" {
					first = fmt.Sprintf("inputs: %q matched %s", by, f)
				}
				reached = append(reached, f)
			}
		}
		if len(reached) == 0 {
			d.Decision, d.Rule = schema.DecisionUnaffected, "inputs: no changed file matches"
			return d, nil
		}
		if len(reached) > 1 {
			first += fmt.Sprintf(" and %d more", len(reached)-1)
		}
		d.Rule = first
		if s.Select == nil {
			return d, nil
		}
	}
	a := ask(s, reached)
	if s.Select.By == gotestSelector {
		d.Selector = a.Selector
	}
	why := s.Select.By + ": " + a.Reason
	switch {
	case a.All:
		d.Rule = why
	case len(a.Units) == 0:
		d.Decision, d.Rule = schema.DecisionUnaffected, why
	case s.Split == nil:
		d.Rule = why + "; the step is not split, so it runs whole"
	case s.Split.By != s.Select.By && s.Split.By+CoverageSuffix != s.Select.By:
		d.Rule = fmt.Sprintf("%s; split by %s, so it runs whole", why, s.Split.By)
	default:
		d.Decision, d.Rule, d.Units, d.Unaffected = schema.DecisionNarrowed, why, slices.Clone(a.Units), slices.Clone(a.Others)
	}
	return d, nil
}

// Trust records each step's streak and turns an unaffected or narrowed step whose streak is below trust into a full run, unless force.
func Trust(sel []schema.StepSelection, streaks map[string]int, trust int, force bool) {
	for i := range sel {
		d := &sel[i]
		d.Streak = streaks[d.ID]
		if force || (d.Decision != schema.DecisionUnaffected && d.Decision != schema.DecisionNarrowed) {
			continue
		}
		if trust > 0 && d.Streak >= trust {
			continue
		}
		why := "trust is not set in shinsoku.yml"
		if trust > 0 {
			why = fmt.Sprintf("%d agreements in a row, trust needs %d", d.Streak, trust)
		}
		d.Decision, d.Units, d.Unaffected = schema.DecisionFull, nil, nil
		d.Rule = fmt.Sprintf("selection not trusted yet (%s); it said %s", why, d.Rule)
	}
}

// Needs makes every step that a running step needs run too, transitively, whatever its own decision.
func Needs(g port.Gate, sel []schema.StepSelection) {
	index := make(map[string]int, len(sel))
	for i, d := range sel {
		index[d.ID] = i
	}
	for changed := true; changed; {
		changed = false
		for _, s := range g.Steps {
			if sel[index[s.ID]].Decision == schema.DecisionUnaffected {
				continue
			}
			for _, n := range s.Needs {
				d := &sel[index[n]]
				if d.Decision == schema.DecisionUnaffected {
					d.Decision, d.Rule, changed = schema.DecisionAffected, fmt.Sprintf("needed by %s; it said %s", s.ID, d.Rule), true
				}
			}
		}
	}
}

// Apply returns g without its unaffected steps, the unaffected steps, and the units of each narrowed step keyed by its id.
func Apply(g port.Gate, sel []schema.StepSelection) (port.Gate, []port.Step, map[string][]string) {
	byID := make(map[string]schema.StepSelection, len(sel))
	for _, d := range sel {
		byID[d.ID] = d
	}
	out := port.Gate{Name: g.Name, Always: g.Always, Trust: g.Trust}
	var skipped []port.Step
	only := map[string][]string{}
	for _, s := range g.Steps {
		d := byID[s.ID]
		switch d.Decision {
		case schema.DecisionUnaffected:
			skipped = append(skipped, s)
			continue
		case schema.DecisionNarrowed:
			only[s.ID] = d.Units
		}
		out.Steps = append(out.Steps, s)
	}
	return out, skipped, only
}

// Hash is a digest of the changed paths, sorted, so two runs on the same change can be matched.
func Hash(files []string) string {
	sorted := slices.Sorted(slices.Values(files))
	sum := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}
