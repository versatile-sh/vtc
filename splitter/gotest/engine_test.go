package gotest_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

func engineCommands(t *testing.T, s port.Step, vxtest func() bool) []string {
	t.Helper()
	p, err := gotest.Splitter{Runner: runner(), Self: "/opt/shinsoku", Vxtest: vxtest}.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 3})
	if err != nil {
		t.Fatal(err)
	}
	return commands(p)
}

func onHand() bool { return true }

func missing() bool { return false }

func TestTheShardsRunThroughVxtestWhenItIsOnHand(t *testing.T) {
	cases := map[string]struct {
		engine, binaries string
		vxtest           func() bool
		prefix           string
	}{
		"on hand":                    {vxtest: onHand, prefix: "/opt/shinsoku go-test " + gotest.EngineWord + " -json "},
		"on hand with reuse":         {binaries: "reuse", vxtest: onHand, prefix: "/opt/shinsoku go-test " + gotest.EngineWord + " " + gotest.ReuseWord + " -json "},
		"binaries: build":            {binaries: "build", vxtest: onHand, prefix: "go test -json "},
		"missing":                    {vxtest: missing, prefix: "go test -json "},
		"no lookup":                  {prefix: "go test -json "},
		"missing with reuse":         {binaries: "reuse", vxtest: missing, prefix: "/opt/shinsoku go-test -json "},
		"engine: go":                 {engine: "go", vxtest: onHand, prefix: "go test -json "},
		"engine: vxtest when absent": {engine: "vxtest", vxtest: missing, prefix: "/opt/shinsoku go-test " + gotest.EngineWord + " -json "},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := step(port.Split{Target: 2 * time.Minute})
			if c.engine != "" {
				s.Split.Options["engine"] = []string{c.engine}
			}
			if c.binaries != "" {
				s.Split.Options["binaries"] = []string{c.binaries}
			}
			for _, cmd := range engineCommands(t, s, c.vxtest) {
				if !strings.HasPrefix(cmd, c.prefix) {
					t.Fatalf("shard command %q, want the prefix %q", cmd, c.prefix)
				}
			}
			whole, err := gotest.Splitter{Self: "/opt/shinsoku", Vxtest: onHand}.Whole(s)
			if err != nil || !strings.HasPrefix(whole[0], "go test ") {
				t.Fatalf("the unsplit reference run %q (%v) must stay go test", whole, err)
			}
		})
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

func TestAWrapperWithoutAnEngineStaysUnsplitWhenVxtestIsOnHand(t *testing.T) {
	s := step(port.Split{Target: time.Minute})
	s.Split.Options["command"] = []string{"mywrap {packages} -- {flags}"}
	s.Run = []string{"mywrap ./... -- -race -count=1 -timeout 75m"}
	for _, cmd := range engineCommands(t, s, onHand) {
		if !strings.HasPrefix(cmd, "mywrap ") {
			t.Fatalf("shard command %q: a wrapper never runs through the engine", cmd)
		}
	}
}
