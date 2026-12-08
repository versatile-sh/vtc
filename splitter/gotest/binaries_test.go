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

func TestEngineVxtestRunsTheShardsThroughTheEngineAndTheReferenceThroughGoTest(t *testing.T) {
	s := step(port.Split{Target: 2 * time.Minute})
	s.Split.Options["engine"] = []string{"vxtest"}
	p, err := gotest.Splitter{Runner: runner(), Self: "/opt/shinsoku"}.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range commands(p) {
		if !strings.HasPrefix(c, "/opt/shinsoku go-test "+gotest.EngineWord+" -json ") {
			t.Fatalf("shard command %q does not run the vxtest engine", c)
		}
	}
	whole, err := gotest.Splitter{Self: "/opt/shinsoku"}.Whole(s)
	if err != nil || !strings.HasPrefix(whole[0], "go test ") {
		t.Fatalf("the unsplit reference run %q (%v) must stay go test", whole, err)
	}
}

func TestEngineRefusesAnUnknownValueAndAWrapper(t *testing.T) {
	bad := step(port.Split{Target: time.Minute})
	bad.Split.Options["engine"] = []string{"fast"}
	wrapped := step(port.Split{Target: time.Minute})
	wrapped.Split.Options["engine"] = []string{"vxtest"}
	wrapped.Split.Options["command"] = []string{"mywrap {packages} -- {flags}"}
	wrapped.Run = []string{"mywrap ./... -- -race -count=1 -timeout 75m"}
	for want, s := range map[string]port.Step{"not go or vxtest": bad, "engine: vxtest with a wrapper command": wrapped} {
		if _, err := (gotest.Splitter{}).Whole(s); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
}
