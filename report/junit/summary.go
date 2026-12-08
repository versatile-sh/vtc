package junit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Summary renders a Markdown CI summary: totals, failed tests, the ten slowest packages and shard wall times.
// A stream with an empty Name counts in the totals and is left out of the shard table.
func Summary(streams ...Stream) string {
	m, err := assemble(streams)
	if err != nil {
		return fmt.Sprintf("junit: %s\n", err)
	}
	return m.markdown()
}

func (m model) markdown() string {
	var tests, failures, skipped int
	var elapsed float64
	for _, s := range m.suites {
		nt, nf, _, ns := tally(s.cases)
		tests += nt
		failures += nf
		skipped += ns
		elapsed += s.elapsed
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s, %s, %d failed, %d skipped in %ss\n",
		count(len(m.suites), "package", "packages"),
		count(tests, "test", "tests"),
		failures, skipped, seconds(elapsed))
	b.WriteString("\n### Failed tests\n\n")
	b.WriteString("| Package | Test | Failure |\n| --- | --- | --- |\n")
	for _, row := range failedRows(m.suites) {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", cell(row.pkg), cell(row.name), cell(row.msg))
	}
	b.WriteString("\n### Slowest packages\n\n")
	b.WriteString("| Package | Time |\n| --- | --- |\n")
	for _, s := range slowest(m.suites, 10) {
		fmt.Fprintf(&b, "| %s | %s |\n", cell(s.name), cell(seconds(s.elapsed)+"s"))
	}
	labelled := labelledShards(m.shards)
	if len(labelled) == 0 {
		return b.String()
	}
	b.WriteString("\n### Shards\n\n")
	b.WriteString("| Shard | Wall |\n| --- | --- |\n")
	for _, sh := range labelled {
		fmt.Fprintf(&b, "| %s | %s |\n", cell(sh.name), cell(seconds(sh.wall)+"s"))
	}
	return b.String()
}

type failRow struct {
	pkg  string
	name string
	msg  string
}

func failedRows(suites []suite) []failRow {
	var rows []failRow
	for _, s := range suites {
		for _, c := range s.cases {
			if c.status != "fail" {
				continue
			}
			rows = append(rows, failRow{pkg: s.name, name: c.name, msg: firstLine(c.output)})
		}
	}
	slices.SortFunc(rows, func(a, b failRow) int {
		if c := strings.Compare(a.pkg, b.pkg); c != 0 {
			return c
		}
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		return strings.Compare(a.msg, b.msg)
	})
	return rows
}

func slowest(suites []suite, n int) []suite {
	out := slices.Clone(suites)
	slices.SortFunc(out, func(a, b suite) int {
		switch {
		case a.elapsed < b.elapsed:
			return 1
		case a.elapsed > b.elapsed:
			return -1
		default:
			return strings.Compare(a.name, b.name)
		}
	})
	if len(out) > n {
		return out[:n]
	}
	return out
}

func labelledShards(shards []shard) []shard {
	var out []shard
	for _, sh := range shards {
		if sh.labelled {
			out = append(out, sh)
		}
	}
	slices.SortFunc(out, func(a, b shard) int {
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		return a.index - b.index
	})
	return out
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func cell(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}
