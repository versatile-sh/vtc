package playwright_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

type way []map[string]string

func path(nodes ...string) way {
	out := way{}
	for _, n := range nodes {
		node, only, _ := strings.Cut(n, "!")
		out = append(out, map[string]string{"node": node, "only": only})
	}
	return out
}

func focusedListing(t *testing.T, projects string, of func(playwright.Test) way) playwright.Listing {
	t.Helper()
	root := reachTree(t)
	plain, err := playwright.New(realReport{root: root, facts: projects})
	if err != nil {
		t.Fatal(err)
	}
	listing, err := plain.List(t.Context(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	focus := map[string]way{}
	for _, test := range listing.Tests {
		focus[test.ID] = of(test)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(projects), &doc); err != nil {
		t.Fatal(err)
	}
	doc["focus"] = focus
	facts, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	marked, err := playwright.New(realReport{root: root, facts: string(facts)})
	if err != nil {
		t.Fatal(err)
	}
	if listing, err = marked.List(t.Context(), root, nil); err != nil {
		t.Fatal(err)
	}
	return listing
}

func TestLeftOutCountsWhatATestOnlyKeepsPlaywrightFromRunning(t *testing.T) {
	suite := map[string]string{"a.spec.ts": "/1/0", "b.spec.ts": "/1/1", "c.spec.ts": "/1/2", "setup.spec.ts": "/0/0"}
	for _, c := range []struct {
		name    string
		marks   []string
		planned []string
		left    int
		at      []string
	}{
		{name: "no mark"},
		{name: "one spec of a project with a setup, which still runs", marks: []string{"a.spec.ts"}, left: 2, at: []string{"a.spec.ts:3"}},
		{name: "two specs", marks: []string{"a.spec.ts", "c.spec.ts"}, left: 1, at: []string{"a.spec.ts:3", "c.spec.ts:3"}},
		{name: "every spec that has no dependant", marks: []string{"a.spec.ts", "b.spec.ts", "c.spec.ts"}},
		{name: "the setup alone", marks: []string{"setup.spec.ts"}, left: 3, at: []string{"setup.spec.ts:3"}},
		{name: "a mark outside the tests that are to run", marks: []string{"a.spec.ts"}, planned: []string{"b.spec.ts", "c.spec.ts"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			listing := focusedListing(t, loginFirst, func(test playwright.Test) way {
				file := suite[test.File]
				if slices.Contains(c.marks, test.File) {
					return path(file[:2], file, file+"/0!"+test.File+":3")
				}
				return path(file[:2], file, file+"/0")
			})
			if (listing.Focused() != "") != (len(c.marks) > 0) {
				t.Fatalf("the first mark is %q", listing.Focused())
			}
			if c.planned != nil {
				var ids []string
				for _, test := range listing.Tests {
					if slices.Contains(c.planned, test.File) {
						ids = append(ids, test.ID)
					}
				}
				listing = listing.Of(ids)
			}
			err := listing.LeftOut()
			var focus *playwright.FocusError
			if c.left == 0 {
				if err != nil {
					t.Fatalf("nothing is left out, got %v", err)
				}
				return
			}
			if !errors.As(err, &focus) || !errors.Is(err, playwright.ErrInvalidInput) || focus.Left != c.left || focus.Of != len(listing.Tests) || !slices.Equal(focus.At, c.at) {
				t.Fatalf("got %v, want %d left out by %q", err, c.left, c.at)
			}
		})
	}
}

func TestAMarkInsideAMarkedGroupNarrowsTheGroup(t *testing.T) {
	listing := focusedListing(t, `{"projects": [{"name": "chromium"}]}`, func(test playwright.Test) way {
		switch test.File {
		case "a.spec.ts":
			return path("/0", "/0/0", "/0/0/0!a.spec.ts:2", "/0/0/0/0!a.spec.ts:3")
		case "b.spec.ts":
			return path("/0", "/0/0", "/0/0/0!a.spec.ts:2", "/0/0/0/1")
		}
		return path("/0", "/0/1", "/0/1/0")
	})
	var focus *playwright.FocusError
	if err := listing.LeftOut(); !errors.As(err, &focus) || focus.Left != 3 || focus.Where() != "a.spec.ts:2, a.spec.ts:3" || focus.Alone != "a.spec.ts:3" {
		t.Fatalf("got %v, want the three tests beside the inner mark left out", err)
	}
}
