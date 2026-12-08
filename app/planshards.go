package app

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/report/term"
)

const shownUnits = 3

func shardViews(g port.Gate, plans map[string]port.SplitPlan) []port.ShardView {
	next := map[string]int{}
	var out []port.ShardView
	for _, s := range g.Steps {
		if s.SplitOf == "" {
			continue
		}
		shards := plans[s.SplitOf].Shards
		i := next[s.SplitOf]
		next[s.SplitOf]++
		if i >= len(shards) {
			continue
		}
		out = append(out, port.ShardView{ID: s.ID, SplitOf: s.SplitOf, Estimate: shards[i].Estimate, Units: shards[i].Units})
	}
	return out
}

func renderShards(w io.Writer, p term.Palette, view port.PlanView, all bool) {
	for _, split := range view.Splits {
		var shards []port.ShardView
		var sum time.Duration
		for _, s := range view.Shards {
			if s.SplitOf == split.ID {
				shards = append(shards, s)
				sum += s.Estimate
			}
		}
		if len(shards) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s\n", p.Bold(spreadLine(split)))
		mean := sum / time.Duration(len(shards))
		rows := make([][]string, len(shards))
		for i, s := range shards {
			est, vs := "-", "-"
			if split.Balanced && s.Estimate > 0 {
				est, vs = term.Dur(s.Estimate.Milliseconds()), term.Trend(s.Estimate.Milliseconds(), mean.Milliseconds())
			}
			rows[i] = []string{s.ID, strconv.Itoa(len(s.Units)), est, vs, unitList(s.Units, all)}
		}
		term.Table(w, p, []term.Col{{Head: "SHARD"}, {Head: "UNITS", Right: true}, {Head: "EST", Right: true}, {Head: "VS MEAN", Right: true}, {Head: "FIRST UNITS"}}, rows, nil)
	}
}

func spreadLine(split port.SplitSummary) string {
	line := fmt.Sprintf("%s: %s", split.ID, plural(split.Shards, "shard"))
	if !split.Balanced || split.Max <= 0 {
		return line + ", no recorded time: even by size"
	}
	spread := split.Max - split.Min
	return fmt.Sprintf("%s, slowest %s, fastest %s, spread %s (%d%%)", line, term.Dur(split.Max.Milliseconds()), term.Dur(split.Min.Milliseconds()), term.Dur(spread.Milliseconds()), int(spread*100/split.Max))
}

func unitList(units []string, all bool) string {
	if all || len(units) <= shownUnits {
		return strings.Join(units, " ")
	}
	return fmt.Sprintf("%s +%d", strings.Join(units[:shownUnits], " "), len(units)-shownUnits)
}
