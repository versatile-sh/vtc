package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/port"
)

func TestErrorCodesAreUniqueWellFormedAndDocumented(t *testing.T) {
	agents, err := os.ReadFile("../AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[ErrorCode]bool{}
	for _, c := range errorCatalog {
		if seen[c.Code] {
			t.Errorf("%s is listed twice", c.Code)
		}
		seen[c.Code] = true
		if !codePattern.MatchString(string(c.Code)) {
			t.Errorf("%s does not match %s", c.Code, codePattern)
		}
		if c.Exit != ExitUsage && c.Exit != ExitFail {
			t.Errorf("%s exits %d, not a documented status", c.Code, c.Exit)
		}
		for name, text := range map[string]string{"cause": c.Cause, "fix": c.Fix} {
			if strings.TrimSpace(text) == "" || strings.ContainsAny(text, "\n\r") {
				t.Errorf("%s: the %s must be one non-empty line, got %q", c.Code, name, text)
			}
		}
		if !strings.Contains(string(agents), "`"+string(c.Code)+"`") {
			t.Errorf("%s is not documented in AGENTS.md", c.Code)
		}
	}
}

func TestEveryErrorGetsACodeOfTheCatalog(t *testing.T) {
	cases := map[ErrorCode]error{
		codeUnknownCommand: codedUsage(codeUnknownCommand, "unknown command"),
		codeUsage:          badUsage("bad"),
		codeNoRun:          fmt.Errorf("no run: %w", port.ErrNotFound),
		codeInvalid:        fmt.Errorf("broken: %w", port.ErrInvalid),
		codeInterrupted:    fmt.Errorf("stopped: %w", context.Canceled),
		codeInternal:       errors.New("disk full"),
		codeNoConfig:       fmt.Errorf("wrapped: %w", coded(codeNoConfig, errors.New("no shinsoku.yml"))),
	}
	for want, err := range cases {
		got := codeOf(err)
		if got != want {
			t.Errorf("codeOf(%v) = %s, want %s", err, got, want)
		}
		if _, ok := errorClassOf(got); !ok {
			t.Errorf("%s is not in the catalog", got)
		}
	}
}

func TestWantsJSONFollowsTheLastJSONFlagBeforeTheSeparator(t *testing.T) {
	for args, want := range map[string]bool{
		"ls --json":               true,
		"ls -json":                true,
		"ls --json=false":         false,
		"ls --json --json=0":      false,
		"ls --json=true":          true,
		"ls":                      false,
		"go-test -- --json":       false,
		"run --label json":        false,
		"run --jsonish":           false,
		"run --json=notabool":     false,
		"explain --json VTC-E001": true,
	} {
		if got := wantsJSON(strings.Fields(args)); got != want {
			t.Errorf("wantsJSON(%q) = %v, want %v", args, got, want)
		}
	}
}

func TestShardRefusalJSONWithholdsGOFLAGSValues(t *testing.T) {
	err := identityRefusal(2, []string{`GOFLAGS: "-tags=secret" in the plan, "-mod=mod" here`, `tree: "a" in the plan, "b" here`})
	if !strings.Contains(err.Error(), "-tags=secret") {
		t.Fatalf("the human message lost the values: %v", err)
	}
	var b bytes.Buffer
	writeErrorJSON(&b, err)
	out := b.String()
	if strings.Contains(out, "secret") || strings.Contains(out, "-mod=mod") || !strings.Contains(out, "GOFLAGS: differs from the plan (values withheld)") || !strings.Contains(out, `tree: \"a\" in the plan`) || !strings.Contains(out, `"code":"VTC-E030"`) {
		t.Fatalf("JSON message: %s", out)
	}
}
