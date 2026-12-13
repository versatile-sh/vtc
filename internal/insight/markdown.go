package insight

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

// HintFloorMS is the shortest run wall time that may print a hint, so small runs stay quiet.
const HintFloorMS = 10_000

var hintKinds = []string{KindSlowTests, KindShardImbalance, KindSetupHeavy, KindWaitBound, KindDominantTest, KindSerialPackage}

// Hint returns the one line a normal run prints about its largest bottleneck, and false when none crosses a threshold.
func Hint(r Report) (string, bool) {
	if r.Run.WallMS < HintFloorMS {
		return "", false
	}
	for _, f := range r.Findings {
		for _, k := range hintKinds {
			if f.Kind == k {
				return fmt.Sprintf("shinsoku hint: %s; run \"shinsoku profile --last\" for details", f.Detail), true
			}
		}
	}
	return "", false
}

// WriteMarkdown writes the short, agent-readable form of r: findings first, each with its evidence and fix class.
func WriteMarkdown(w io.Writer, r Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Profile of run %s\n\n", r.Run.Name)
	fmt.Fprintf(&b, "Gate `%s`, %s: wall %s, CPU %s, peak memory %d MiB, test time %s; history of %d earlier runs.\n\n",
		r.Run.Gate, r.Run.Status, dur(r.Run.WallMS), dur(r.Run.CPUMS), r.Run.PeakRSSKiB/1024, dur(r.Run.TestMS), r.History)
	b.WriteString("## Findings\n\n")
	if len(r.Findings) == 0 {
		b.WriteString("No finding crossed a threshold.\n\n")
	}
	for i, f := range r.Findings {
		fmt.Fprintf(&b, "### %d. %s: %s\n\n", i+1, f.Kind, f.Subject)
		fmt.Fprintf(&b, "- Evidence: %s.\n", f.Detail)
		fmt.Fprintf(&b, "- Metrics: %s.\n", metrics(f.Evidence))
		fmt.Fprintf(&b, "- Time at stake: %s.\n", dur(f.ImpactMS))
		fmt.Fprintf(&b, "- Fix class: %s.\n\n", f.Fix)
	}
	b.WriteString("## Steps\n\n| step | status | wall | CPU | peak MiB | share |\n|---|---|---|---|---|---|\n")
	for _, s := range r.Run.Steps {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %d | %.0f%% |\n", s.ID, s.Status, dur(s.WallMS), dur(s.CPUMS), s.PeakRSSKiB/1024, s.Share*100)
	}
	b.WriteString("\n## Slowest packages\n\n| package | time | tests | in tests | setup | share |\n|---|---|---|---|---|---|\n")
	for _, p := range r.Packages {
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %.0f%% |\n", p.Name, dur(p.MS), p.Tests, dur(p.TestMS), dur(p.SetupMS), p.Share*100)
	}
	b.WriteString("\n## Slowest tests\n\n| test | time | share | earlier runs |\n|---|---|---|---|\n")
	for _, t := range r.Tests {
		fmt.Fprintf(&b, "| %s | %s | %.0f%% | %s |\n", t.Name, dur(t.MS), t.Share*100, msList(t.History))
	}
	b.WriteString("\n## Shards\n\n")
	if len(r.Shards) == 0 {
		b.WriteString("No split step ran in several shards.\n")
	}
	for _, s := range r.Shards {
		fmt.Fprintf(&b, "- %s: %d shards, slowest %s at %s, mean %s, imbalance %.2f", s.Step, s.Shards, s.Slowest, dur(s.MaxMS), dur(s.MeanMS), s.Imbalance)
		if s.TopUnit != "" {
			fmt.Fprintf(&b, ", largest unit %s at %s", s.TopUnit, dur(s.TopUnitMS))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "\n## Cache\n\n%d of %d Go packages replayed from the test cache (%.0f%%).\n", r.Cache.Cached, r.Cache.Packages, r.Cache.HitRate*100)
	b.WriteString("\n## Flaky\n\n")
	if len(r.Flaky) == 0 {
		b.WriteString("None recorded.\n")
	}
	for _, f := range r.Flaky {
		fmt.Fprintf(&b, "- %s: failed %d of %d runs (%s)\n", f.Name, f.Failed, f.Runs, f.Source)
	}
	b.WriteString("\n## Regressions\n\n")
	if len(r.Regressions) == 0 {
		b.WriteString("None against the history.\n")
	}
	for _, g := range r.Regressions {
		fmt.Fprintf(&b, "- %s: %s against a p75 of %s over %d runs (spread %.2f)\n", g.Name, dur(g.MS), dur(g.P75MS), g.Samples, g.Spread)
	}
	b.WriteString("\n## Profiles\n\n")
	if len(r.Profiles) == 0 {
		b.WriteString("No package was rerun with profiles.\n")
	}
	for _, p := range r.Profiles {
		fmt.Fprintf(&b, "- %s: wall %s, CPU %s", p.Package, dur(p.WallMS), dur(p.CPUMS))
		for _, f := range [][2]string{{"CPU profile", p.CPU}, {"memory profile", p.Mem}, {"top", p.Top}} {
			if f[1] != "" {
				fmt.Fprintf(&b, ", %s `%s`", f[0], f[1])
			}
		}
		if p.Error != "" {
			fmt.Fprintf(&b, " (%s)", p.Error)
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func metrics(m map[string]int64) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%d", k, m[k])
	}
	return strings.Join(parts, ", ")
}

func msList(ms []int64) string {
	if len(ms) == 0 {
		return "-"
	}
	parts := make([]string, len(ms))
	for i, v := range ms {
		parts[i] = dur(v)
	}
	return strings.Join(parts, " ")
}
