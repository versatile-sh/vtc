package gotest_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

func TestBinariesReuseRunsTheShardsThroughGoTestOfThisBinary(t *testing.T) {
	s := step(port.Split{Target: 2 * time.Minute})
	s.Split.Options["binaries"] = []string{"reuse"}
	p, err := gotest.Splitter{Runner: runner(), Self: "/opt/vt c/shinsoku"}.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 3})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`'/opt/vt c/shinsoku' go-test -json -race -count=1 -timeout 75m m/a m/d > "$SHINSOKU_RESULTS"`,
		`'/opt/vt c/shinsoku' go-test -json -race -count=1 -timeout 75m m/b m/e > "$SHINSOKU_RESULTS"`,
		`'/opt/vt c/shinsoku' go-test -json -race -count=1 -timeout 75m m/c > "$SHINSOKU_RESULTS"`,
	}
	if got := commands(p); !slices.Equal(got, want) {
		t.Fatalf("commands =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	whole, err := gotest.Splitter{Self: "/opt/shinsoku"}.Whole(s)
	if err != nil || !strings.HasPrefix(whole[0], "go test ") {
		t.Fatalf("the unsplit reference run %q (%v) must stay go test", whole, err)
	}
}

func TestBinariesRefusesAnUnknownValueAndAWrapper(t *testing.T) {
	bad := step(port.Split{Target: time.Minute})
	bad.Split.Options["binaries"] = []string{"keep"}
	wrapped := step(port.Split{Target: time.Minute})
	wrapped.Split.Options["binaries"] = []string{"reuse"}
	wrapped.Split.Options["command"] = []string{"mywrap {packages} -- {flags}"}
	wrapped.Run = []string{"mywrap ./... -- -race -count=1 -timeout 75m"}
	for want, s := range map[string]port.Step{"not reuse or link": bad, "with a wrapper command": wrapped} {
		if _, err := (gotest.Splitter{}).Whole(s); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
}

func TestBinariesAreReusedByDefaultOnlyWhenEveryRunIsCountOne(t *testing.T) {
	self := gotest.Splitter{Runner: runner(), Self: "/opt/shinsoku"}
	plan := func(s port.Step) []string {
		p, err := self.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 3})
		if err != nil {
			t.Fatal(err)
		}
		return commands(p)
	}
	def := plan(step(port.Split{Target: 2 * time.Minute}))
	if !strings.HasPrefix(def[0], "/opt/shinsoku go-test -json -race -count=1") {
		t.Fatalf("default shard = %q, want it to run through go-test", def[0])
	}
	link := step(port.Split{Target: 2 * time.Minute})
	link.Split.Options["binaries"] = []string{"link"}
	if got := plan(link); !strings.HasPrefix(got[0], "go test -json") {
		t.Fatalf("binaries: link shard = %q, want go test", got[0])
	}
	cached := step(port.Split{Target: 2 * time.Minute})
	cached.Split.Options["flags"] = []string{"-race -timeout 75m"}
	cached.Run = []string{"go test -race -timeout 75m ./..."}
	if got := plan(cached); !strings.HasPrefix(got[0], "go test -json") {
		t.Fatalf("shard that may replay the cache = %q, want go test", got[0])
	}
}
