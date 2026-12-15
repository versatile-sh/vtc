package gotest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/balance"
)

func (g *Go) planCount(ctx context.Context, opts Options, tmpl string, pkgs []string) (Plan, error) {
	if opts.Target != 0 || opts.Overhead < 0 {
		return Plan{}, fmt.Errorf("%w: set exactly one of target and count, and no negative overhead", ErrInvalidInput)
	}
	plan := Plan{Dir: opts.Dir, Patterns: slices.Clone(opts.Patterns), Listing: Listing{Packages: slices.Clone(pkgs), Tests: map[string][]string{}}}
	in := AssignInput{Packages: pkgs, Times: opts.Times, Count: opts.Count, Overhead: opts.Overhead, Previous: opts.Previous, Merges: opts.Merges}
	if opts.CutTests {
		in.Tests = map[string][]string{}
		heavy := newModel(in).heavy(opts.Times)
		known := g.testFilesOf(ctx, opts.Dir, heavy)
		for _, p := range heavy {
			tests, note, err := g.listTests(ctx, opts.Dir, p, known)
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

const (
	groupStart = "{ s=0; "
	groupJoin  = " || s=$?; "
	groupEnd   = "exit $s; }"
)

// Plain reports whether command runs nothing but go test: one go test of plain or single-quoted words, or a Commands
// group of them, with an optional trailing redirect; then only go test reads what $TMPDIR holds.
func Plain(command, redirect string) bool {
	body := strings.TrimSuffix(command, redirect)
	inner, grouped := strings.CutPrefix(body, groupStart)
	if !grouped {
		return plainGoTest(body)
	}
	inner, closed := strings.CutSuffix(inner, groupEnd)
	parts := strings.Split(inner, groupJoin)
	if !closed || len(parts) < 2 || parts[len(parts)-1] != "" {
		return false
	}
	for _, p := range parts[:len(parts)-1] {
		if !plainGoTest(p) {
			return false
		}
	}
	return true
}

func goTests(command, redirect string) (head string, parts []string, tail string, ok bool) {
	if !Plain(command, redirect) {
		return "", nil, "", false
	}
	tail = redirect
	if !strings.HasSuffix(command, redirect) {
		tail = ""
	}
	body := strings.TrimSuffix(command, tail)
	inner, grouped := strings.CutPrefix(body, groupStart)
	if !grouped {
		return "", []string{body}, tail, true
	}
	inner = strings.TrimSuffix(inner, groupEnd)
	parts = strings.Split(inner, groupJoin)
	return groupStart, parts[:len(parts)-1], groupJoin + groupEnd + tail, true
}

// Calls returns the words after "go test" of each go test of a Plain command, in order; ok is false when it is not Plain.
func Calls(command, redirect string) ([][]string, bool) {
	_, parts, _, ok := goTests(command, redirect)
	if !ok {
		return nil, false
	}
	out := make([][]string, 0, len(parts))
	for _, p := range parts {
		words, _ := shellWords(p)
		out = append(out, words[2:])
	}
	return out, true
}

// WithFlag returns a Plain command whose n-th go test also gets flag(n), single-quoted, right after "go test"; ok is
// false when command is not Plain or a flag holds a single quote.
func WithFlag(command, redirect string, flag func(n int) string) (string, bool) {
	head, parts, tail, ok := goTests(command, redirect)
	if !ok {
		return "", false
	}
	for n, p := range parts {
		f := flag(n)
		rest, plain := strings.CutPrefix(p, "go test ")
		if !plain || strings.Contains(f, "'") {
			return "", false
		}
		parts[n] = "go test '" + f + "' " + rest
	}
	if head == "" {
		return parts[0] + tail, true
	}
	return head + strings.Join(parts, groupJoin) + tail, true
}

func plainGoTest(command string) bool {
	words, ok := shellWords(command)
	if !ok || len(words) < 2 || words[0] != "go" || words[1] != "test" {
		return false
	}
	for _, w := range words[2:] {
		name, _, _ := strings.Cut(strings.TrimLeft(w, "-"), "=")
		if strings.HasPrefix(w, "-") && (name == "exec" || name == "toolexec") {
			return false
		}
	}
	return true
}

// Words splits a command of plain and single-quoted words; ok is false when it holds anything a shell would interpret.
func Words(command string) ([]string, bool) { return shellWords(command) }

func shellWords(command string) ([]string, bool) {
	var words []string
	var word strings.Builder
	inWord := false
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case c == ' ':
			if inWord {
				words, inWord = append(words, word.String()), false
				word.Reset()
			}
		case c == '\'':
			end := strings.IndexByte(command[i+1:], '\'')
			if end < 0 {
				return nil, false
			}
			word.WriteString(command[i+1 : i+1+end])
			i, inWord = i+1+end, true
		case plainByte(c):
			word.WriteByte(c)
			inWord = true
		default:
			return nil, false
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, true
}

func plainByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("_./:@%+=,-", c) >= 0
}
