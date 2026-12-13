package trace

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

const topN = 5

func writeSummary(w io.Writer, path string, wall, cpu, child time.Duration, rss, childRSS int64, spans []row, spawns map[string]*tally) {
	fmt.Fprintf(w, "trace    %s: wall %s, cpu %s (self %s, children %s), peak rss %s self, %s largest child\n",
		path, ms(wall), ms(cpu+child), ms(cpu), ms(child), mib(rss), mib(childRSS))
	byWall := slices.Clone(spans)
	slices.SortStableFunc(byWall, func(a, b row) int { return cmp.Compare(b.wall, a.wall) })
	fmt.Fprintf(w, "wall     %s\n", top(byWall, func(r row) time.Duration { return r.wall }))
	byCPU := slices.Clone(spans)
	slices.SortStableFunc(byCPU, func(a, b row) int { return cmp.Compare(b.cpu, a.cpu) })
	fmt.Fprintf(w, "cpu      %s\n", top(byCPU, func(r row) time.Duration { return r.cpu }))
	names := make([]string, 0, len(spawns))
	for name := range spawns {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(spawns[b].wall, spawns[a].wall), cmp.Compare(a, b))
	})
	parts := make([]string, 0, len(names))
	for _, name := range names {
		t := spawns[name]
		parts = append(parts, fmt.Sprintf("%s x%d %s/%s", name, t.n, ms(t.wall), ms(t.cpu)))
	}
	fmt.Fprintf(w, "spawns   %s\n", cmp.Or(strings.Join(parts, " · "), "none"))
}

func top(rows []row, value func(row) time.Duration) string {
	parts := make([]string, 0, topN)
	for _, r := range rows[:min(topN, len(rows))] {
		parts = append(parts, fmt.Sprintf("%s/%s %s", r.phase, r.name, ms(value(r))))
	}
	return cmp.Or(strings.Join(parts, " · "), "none")
}

func ms(d time.Duration) string {
	return fmt.Sprintf("%dms", d.Milliseconds())
}

func mib(kib int64) string {
	return fmt.Sprintf("%dMiB", kib/1024)
}
