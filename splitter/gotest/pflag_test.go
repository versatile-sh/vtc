package gotest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

func pStep(flags string) port.Step {
	s := step(port.Split{Shards: 2})
	s.Split.Options = map[string][]string{"flags": {flags}}
	s.Run = []string{strings.Join(strings.Fields("go test "+flags+" ./..."), " ")}
	return s
}

func TestCIStepTakesOutTheLastPackageLimitAndKeepsTheStepValid(t *testing.T) {
	for flags, want := range map[string]struct{ p, kept string }{
		"-count=1 -p 1 -race": {"1", "-count=1 -race"},
		"-p=4 -count=1":       {"4", "-count=1"},
		"-p 1 -p 3":           {"3", ""},
		"-count=1":            {"", "-count=1"},
	} {
		t.Run(flags, func(t *testing.T) {
			if _, err := gotest.Flags(pStep(flags)); want.p != "" && err == nil {
				t.Fatalf("Flags accepted -p without CIStep")
			}
			got, p, err := gotest.CIStep(pStep(flags))
			if err != nil || p != want.p {
				t.Fatalf("CIStep = %q, %v; want p %q", p, err, want.p)
			}
			kept, err := gotest.Flags(got)
			if err != nil || kept != want.kept {
				t.Fatalf("Flags(CIStep) = %q, %v; want %q", kept, err, want.kept)
			}
			if _, err := (gotest.Splitter{}).Whole(got); err != nil {
				t.Fatalf("Whole(CIStep): %v", err)
			}
		})
	}
}

func TestCIStepRefusesAPackageLimitItCannotRead(t *testing.T) {
	for flags, want := range map[string]string{"-p": "without a value", "-p x": "not a positive number", "-p=0": "not a positive number"} {
		_, _, err := gotest.CIStep(pStep(flags))
		if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Fatalf("flags %q: err = %v, want %q", flags, err, want)
		}
	}
}

func TestSingleMachineRunStillRefusesThePackageLimit(t *testing.T) {
	if _, err := (gotest.Splitter{}).Whole(pStep("-count=1 -p 1")); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "-p") {
		t.Fatalf("err = %v, want a refusal naming -p", err)
	}
}
