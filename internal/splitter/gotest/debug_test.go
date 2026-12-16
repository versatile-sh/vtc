package gotest_test

import (
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

func TestDebugReachesTheEngineOnlyWhenAskedFor(t *testing.T) {
	with := gotest.EngineWord + " " + gotest.DebugWord + " "
	for name, c := range map[string]struct {
		option string
		flag   bool
		engine func() bool
		word   bool
	}{
		"not asked":          {engine: onHand},
		"debug: false":       {option: "false", engine: onHand},
		"debug: true":        {option: "true", engine: onHand, word: true},
		"--debug":            {flag: true, engine: onHand, word: true},
		"without the engine": {option: "true", engine: missing},
	} {
		t.Run(name, func(t *testing.T) {
			s := step(port.Split{Target: 2 * time.Minute})
			if c.option != "" {
				s.Split.Options["debug"] = []string{c.option}
			}
			sp := gotest.Splitter{Runner: runner(), Self: "/opt/vtc", Vxtest: c.engine}
			p, err := sp.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 3, Debug: c.flag})
			if err != nil {
				t.Fatal(err)
			}
			for _, cmd := range commands(p) {
				if strings.Contains(cmd, with) != c.word {
					t.Fatalf("command %q, want %q in it: %v", cmd, with, c.word)
				}
			}
			if whole, err := sp.Whole(s); err != nil || strings.Contains(whole[0], gotest.DebugWord) {
				t.Fatalf("the reference run %q (%v) must not link with debug", whole, err)
			}
		})
	}
}

func TestDebugIsRefusedWhereTheEngineCannotRun(t *testing.T) {
	for name, opts := range map[string]map[string][]string{
		"a value":    {"debug": {"4"}},
		"engine: go": {"debug": {"true"}, "engine": {"go"}},
		"binaries":   {"debug": {"true"}, "binaries": {"reuse"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := step(port.Split{Target: 2 * time.Minute})
			s.Split.Options = opts
			sp := gotest.Splitter{Runner: runner(), Self: "/opt/vtc", Vxtest: onHand}
			if _, err := sp.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 3}); err == nil {
				t.Fatal("want the step refused")
			}
		})
	}
}
