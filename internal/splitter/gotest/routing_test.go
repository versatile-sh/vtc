package gotest_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

func routedStep(options map[string][]string) port.Step {
	s := wrapperStep(".bin/vxtest --all {packages} -- {flags}")
	for k, v := range options {
		s.Split.Options[k] = v
	}
	return s
}

func TestCIRoutingReadsModulesAndRulesInOrder(t *testing.T) {
	r, err := gotest.CIRouting(routedStep(map[string][]string{
		"modules":       {".", "bench/"},
		"package-flags": {"example.com/m/test/...=-short -count=1", "example.com/m/test/spawn=-timeout=5m"},
		"package-env":   {"example.com/m/test/spawn=VXTEST_SPAWNTRACE=off"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".", "bench"}; !slices.Equal(r.Modules, want) {
		t.Fatalf("modules %v, want %v", r.Modules, want)
	}
	flags, env := r.Of("example.com/m/test/spawn")
	if want := []string{"-short", "-count=1", "-timeout=5m"}; !slices.Equal(flags, want) || !slices.Equal(env, []string{"VXTEST_SPAWNTRACE=off"}) {
		t.Fatalf("spawn flags %v env %v", flags, env)
	}
	if flags, env := r.Of("example.com/m/test/other"); !slices.Equal(flags, []string{"-short", "-count=1"}) || len(env) != 0 {
		t.Fatalf("subtree flags %v env %v", flags, env)
	}
	if flags, env := r.Of("example.com/m/testing"); len(flags) != 0 || len(env) != 0 {
		t.Fatalf("a sibling that only shares the prefix text got flags %v env %v", flags, env)
	}
	if !strings.Contains(r.Text(), "modules=.,bench") || !strings.Contains(r.Text(), "env example.com/m/test/spawn=VXTEST_SPAWNTRACE=off") {
		t.Fatalf("text %q", r.Text())
	}
}

func TestCIRoutingRefusesWhatItCannotHonour(t *testing.T) {
	for name, options := range map[string]map[string][]string{
		"escaping module":    {"modules": {"../x"}},
		"absolute module":    {"modules": {"/x"}},
		"twice":              {"modules": {"a", "a/"}},
		"entry without =":    {"package-flags": {"-short"}},
		"a package as flag":  {"package-flags": {"example.com/m/a=example.com/m/b"}},
		"a test selector":    {"package-flags": {"example.com/m/a=-run=TestA"}},
		"env without value":  {"package-env": {"example.com/m/a=NAME"}},
		"env with GOFLAGS":   {"package-env": {"example.com/m/a=GOFLAGS=-v"}},
		"env bad name":       {"package-env": {"example.com/m/a=1X=y"}},
		"a listing flag":     {"package-flags": {"example.com/m/a=-tags=x"}},
		"flags with a space": {"package-flags": {"example.com/m/a b=-short"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := gotest.CIRouting(routedStep(options)); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
