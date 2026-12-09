package gotest_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

type loggedRunner struct {
	fakeRunner
	seen *[]string
}

func (l loggedRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	*l.seen = append(*l.seen, name+" "+strings.Join(args, " "))
	return l.fakeRunner.Run(ctx, dir, name, args...)
}

func TestANarrowedPlanTakesTheSelectedPackagesWithoutListingThemAgain(t *testing.T) {
	var seen []string
	r := loggedRunner{fakeRunner: runner(), seen: &seen}
	req := port.SplitRequest{Step: step(port.Split{Shards: 2}), Root: "/repo", Only: []string{"m/c", "m/a", "m/c"}}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Units.All, []string{"m/c", "m/a"}) {
		t.Fatalf("units %v, want the selected packages once each, in the selection's order", p.Units.All)
	}
	if slices.ContainsFunc(seen, func(c string) bool { return strings.HasPrefix(c, "go list") }) {
		t.Fatalf("calls %q: the selection already listed these packages with the same flags, so planning must not list them again", seen)
	}
	whole, err := gotest.Splitter{Runner: r}.Plan(t.Context(), port.SplitRequest{Step: step(port.Split{Shards: 2}), Root: "/repo"})
	if err != nil || len(whole.Units.All) != 5 || !slices.Contains(seen, "go list -race ./...") {
		t.Fatalf("units %v err %v calls %q: an unnarrowed plan still lists the step's packages", whole.Units.All, err, seen)
	}
}
