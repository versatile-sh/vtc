package playwright

import (
	"fmt"
	"slices"
	"strings"
)

type focus map[string][]focusNode

type focusNode struct {
	Node string `json:"node"`
	Only string `json:"only"`
}

// FocusError says that .only marks, each At a file:line, make Playwright leave out Left of the Of tests that were to run; Alone is a mark
// with no other inside it.
type FocusError struct {
	At       []string
	Alone    string
	Left, Of int
}

// Where names the marks, three at most.
func (e *FocusError) Where() string {
	const shown = 3
	if len(e.At) > shown {
		return fmt.Sprintf("%s and %d more", strings.Join(e.At[:shown], ", "), len(e.At)-shown)
	}
	return strings.Join(e.At, ", ")
}

// Error says where the marks are, how many tests they leave out and what to do.
func (e *FocusError) Error() string {
	return fmt.Sprintf("test.only at %s leaves out %d of %d tests, and shards and runs in CI must run them all (fix: remove the .only; to run only such tests on purpose, name them in the args of the split and in run, as in npx playwright test %s)", e.Where(), e.Left, e.Of, e.Alone)
}

// Unwrap makes it an input that cannot be split.
func (e *FocusError) Unwrap() error { return ErrInvalidInput }

// Focused names the first .only mark of the suite, as file:line; empty when there is none or Playwright does not tell.
func (l Listing) Focused() string {
	var at []string
	for _, way := range l.focus {
		for _, n := range way {
			if n.Only != "" {
				at = append(at, n.Only)
			}
		}
	}
	if len(at) == 0 {
		return ""
	}
	return slices.Min(at)
}

// Of returns l with only the tests of ids.
func (l Listing) Of(ids []string) Listing {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	l.Tests = slices.DeleteFunc(slices.Clone(l.Tests), func(t Test) bool { return !want[t.ID] })
	return l
}

// LeftOut returns a FocusError when .only marks would keep Playwright from running a test of l, and nil otherwise. Like Playwright it keeps, in
// each suite that holds a mark, only the entries that are or hold one, and runs the projects a kept project depends on whole.
func (l Listing) LeftOut() error {
	marked, narrowed := map[string]bool{}, map[string]bool{}
	e := &FocusError{Of: len(l.Tests)}
	for _, t := range l.Tests {
		way := l.focus[t.ID]
		for i, n := range way {
			if n.Only == "" {
				continue
			}
			e.At = append(e.At, n.Only)
			for _, m := range way[:i+1] {
				marked[m.Node], narrowed[parentNode(m.Node)] = true, true
			}
		}
	}
	if len(e.At) == 0 {
		return nil
	}
	var out []Test
	var alone []string
	busy := map[string]bool{}
	for _, t := range l.Tests {
		way := l.focus[t.ID]
		if slices.ContainsFunc(way, func(n focusNode) bool { return !marked[n.Node] && narrowed[parentNode(n.Node)] }) {
			out = append(out, t)
		} else {
			busy[t.Project] = true
			alone = append(alone, lastMark(way))
		}
	}
	whole := l.behind(busy)
	for _, t := range out {
		if busy[t.Project] || !whole[t.Project] {
			e.Left++
		}
	}
	if e.Left == 0 {
		return nil
	}
	slices.Sort(e.At)
	e.At = slices.Compact(e.At)
	if alone = slices.DeleteFunc(alone, func(at string) bool { return at == "" }); len(alone) > 0 {
		e.Alone = slices.Min(alone)
	}
	return e
}

func lastMark(way []focusNode) string {
	for _, n := range slices.Backward(way) {
		if n.Only != "" {
			return n.Only
		}
	}
	return ""
}

func parentNode(node string) string {
	return node[:max(0, strings.LastIndex(node, "/"))]
}

func (l Listing) behind(projects map[string]bool) map[string]bool {
	out := map[string]bool{}
	var todo []string
	for p := range projects {
		todo = append(todo, l.after[p]...)
	}
	for len(todo) > 0 {
		p := todo[0]
		todo = todo[1:]
		if p != "" && !out[p] {
			out[p] = true
			todo = append(todo, l.after[p]...)
		}
	}
	return out
}
