package shadow

import "github.com/versatile-sh/shinsoku/schema"

// Standing is the record of one step across the ledger of a gate: the agreements in a row since the last miss, the totals and the wall saved.
type Standing struct {
	ID         string
	Streak     int
	Total      int
	Agreements int
	Misses     int
	Flakes     []string
	SavedMS    int64
	LastMiss   string
	Selector   string
}

// Standings reads the entries of gate in ledger order: an agreement on a narrowed or unaffected step extends the streak once per
// tree and change, a miss or a differ resets it, a flake or an unproven verdict leaves it.
func Standings(entries []schema.ShadowEntry, gate string) []Standing {
	var order []string
	by := map[string]*Standing{}
	counted := map[string]bool{}
	for _, e := range entries {
		if e.Gate != gate {
			continue
		}
		for _, s := range e.Steps {
			st := by[s.ID]
			if st == nil {
				st = &Standing{ID: s.ID}
				by[s.ID] = st
				order = append(order, s.ID)
			}
			if s.Selector != st.Selector {
				st.Streak, st.Selector = 0, s.Selector
			}
			st.Total++
			st.SavedMS += s.SavedMS
			switch s.Verdict {
			case schema.VerdictAgree:
				key := s.ID + "\x00" + input(e) + "\x00" + e.ChangedHash
				if !tested(s.Decision) || counted[key] {
					continue
				}
				counted[key] = true
				st.Streak++
				st.Agreements++
			case schema.VerdictFlaky:
				st.Flakes = append(st.Flakes, e.Commit+": "+s.Reason)
			case schema.VerdictUnproven:
			default:
				st.Streak = 0
				st.Misses++
				st.LastMiss = e.Commit + ": " + s.Reason
			}
		}
	}
	out := make([]Standing, 0, len(order))
	for _, id := range order {
		out = append(out, *by[id])
	}
	return out
}

// Streaks returns the agreements in a row of every step of gate, keyed by step id.
func Streaks(entries []schema.ShadowEntry, gate string) map[string]int {
	out := map[string]int{}
	for _, s := range Standings(entries, gate) {
		out[s.ID] = s.Streak
	}
	return out
}

// StreaksOf is Streaks for the selectors a gate uses now: a step whose last ledger lines were made by another selector has no streak,
// so a selector that earns trust of its own never inherits the agreements of the one it replaces. Selectors maps a step id to it.
func StreaksOf(entries []schema.ShadowEntry, gate string, selectors map[string]string) map[string]int {
	out := map[string]int{}
	for _, s := range Standings(entries, gate) {
		if s.Selector == selectors[s.ID] {
			out[s.ID] = s.Streak
		}
	}
	return out
}

func tested(decision string) bool {
	return decision == schema.DecisionNarrowed || decision == schema.DecisionUnaffected
}

func input(e schema.ShadowEntry) string {
	if e.Tree != "" {
		return "tree:" + e.Tree
	}
	return "commit:" + e.Commit
}
