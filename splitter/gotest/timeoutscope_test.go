package gotest_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

func processTimeoutStep(options map[string][]string) port.Step {
	s := step(port.Split{Target: time.Minute})
	for k, v := range options {
		s.Split.Options[k] = v
	}
	return s
}

func TestTimeoutScopeProcessAllowsATimeoutWithCutTests(t *testing.T) {
	s := processTimeoutStep(map[string][]string{"tests": {"true"}, "timeout-scope": {"process"}})
	if _, err := (gotest.Splitter{}).Whole(s); err != nil {
		t.Fatalf("tests: true with -timeout and timeout-scope: process: %v", err)
	}
	s.Env = map[string]string{"GOFLAGS": "-timeout=1s"}
	if _, err := (gotest.Splitter{}).Whole(s); err != nil {
		t.Fatalf("GOFLAGS -timeout with timeout-scope: process: %v", err)
	}
}

func TestTimeoutScopeNeedsCutTestsAndTheValueProcess(t *testing.T) {
	for name, options := range map[string]map[string][]string{
		"without tests":  {"timeout-scope": {"process"}},
		"another value":  {"tests": {"true"}, "timeout-scope": {"package"}},
		"a second value": {"tests": {"true"}, "timeout-scope": {"process", "process"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := (gotest.Splitter{}).Whole(processTimeoutStep(options)); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "timeout-scope") {
				t.Fatalf("err = %v, want a refusal naming timeout-scope", err)
			}
		})
	}
}

func TestTheTimeoutRefusalNamesTheScopeThatAllowsIt(t *testing.T) {
	_, err := (gotest.Splitter{}).Whole(processTimeoutStep(map[string][]string{"tests": {"true"}}))
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "timeout-scope: process") {
		t.Fatalf("err = %v, want the refusal to name timeout-scope: process", err)
	}
}
