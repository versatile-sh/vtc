package gotest_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

func wrapperStep(template string) port.Step {
	s := step(port.Split{Shards: 2})
	s.Split.Options = map[string][]string{"flags": {"-count=1"}, "command": {template}}
	s.Run = []string{strings.Join(strings.Fields(strings.NewReplacer("{flags}", "-count=1", "{packages}", "./...").Replace(template)), " ")}
	return s
}

func TestCIWrapperAcceptsOnlyVxtestAll(t *testing.T) {
	for template, want := range map[string][]string{
		".bin/vxtest --all {packages} -- {flags}":      {".bin/vxtest", "--all"},
		"vxtest -all {packages} -- {flags}":            {"vxtest", "-all"},
		"/opt/tools/vxtest -all {packages} -- {flags}": {"/opt/tools/vxtest", "-all"},
	} {
		t.Run(template, func(t *testing.T) {
			got, err := gotest.CIWrapper(wrapperStep(template))
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("CIWrapper = %v, %v; want %v", got, err, want)
			}
		})
	}
}

func TestCIWrapperRefusesEveryOtherWrapper(t *testing.T) {
	for template, field := range map[string]string{
		"vxtest {packages} -- {flags}":                        "without exactly -all",
		"vxtest -all -base origin/main {packages} -- {flags}": "without exactly -all",
		"vxtest -all -granularity=test {packages} -- {flags}": "without exactly -all",
		"vxtest -all -outside all {packages} -- {flags}":      "without exactly -all",
		"vxtest -base origin/main {packages} -- {flags}":      "without exactly -all",
		"vxtest -all=false {packages} -- {flags}":             "without exactly -all",
		".bin/other --all {packages} -- {flags}":              "runs a wrapper command",
		".bin/vxtest-extra --all {packages} -- {flags}":       "runs a wrapper command",
		".bin/vxtest.sh -all {packages} -- {flags}":           "runs a wrapper command",
		".bin/narrow --only-first {packages} -- {flags}":      "runs a wrapper command",
	} {
		t.Run(template, func(t *testing.T) {
			_, err := gotest.CIWrapper(wrapperStep(template))
			if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), field) || !strings.Contains(err.Error(), "vxtest -all {packages} -- {flags}") {
				t.Fatalf("err = %v, want a refusal naming %q and the fix", err, field)
			}
		})
	}
}

func TestCIWrapperIsNilForGoTest(t *testing.T) {
	got, err := gotest.CIWrapper(wrapperStep(gotest.DefaultCommand))
	if err != nil || got != nil {
		t.Fatalf("CIWrapper = %v, %v; want nil for go test", got, err)
	}
}
