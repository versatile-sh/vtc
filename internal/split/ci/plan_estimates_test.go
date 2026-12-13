package ci_test

import (
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func TestBuildFillsTestEstimatesOnlyForWholeCuttablePackages(t *testing.T) {
	in := ci.Input{Task: "test", Identity: identity, Shards: 3, CutTests: true,
		Overhead: 300 * time.Millisecond,
		Packages: []string{"m/slow", "m/pair", "m/one", "m/bare"},
		Declared: decl(map[string][]string{
			"m/slow": {"TestA", "TestB", "TestC"},
			"m/pair": {"TestA", "TestB"},
			"m/one":  {"TestOnly"},
		}),
		Times: times(t, map[string]int64{
			"m/slow TestA": 900, "m/slow TestB": 900, "m/slow TestC": 900,
			"m/pair TestA": 40, "m/pair TestB": 60,
			"m/one TestOnly": 30,
			"m/bare":         20,
		})}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Cut, []string{"m/slow"}) {
		t.Fatalf("cut %v, want [m/slow]", p.Cut)
	}
	if _, ok := p.TestEstimatesMS["m/slow"]; ok {
		t.Fatal("a package the plan already cut has per-test estimates")
	}
	if _, ok := p.TestEstimatesMS["m/one"]; ok || p.TestEstimatesMS["m/bare"] != nil {
		t.Fatalf("estimates %v include a package that cannot be cut", p.TestEstimatesMS)
	}
	if got := p.TestEstimatesMS["m/pair"]; got["TestA"] != 40 || got["TestB"] != 60 || len(got) != 2 {
		t.Fatalf("m/pair estimates %v, want TestA 40 and TestB 60", got)
	}

	off := in
	off.CutTests = false
	whole, err := ci.Build(off)
	if err != nil {
		t.Fatal(err)
	}
	if whole.TestEstimatesMS != nil {
		t.Fatalf("estimates %v without cut tests", whole.TestEstimatesMS)
	}

	filtered := in
	filtered.Identity.Flags = "-count=1 -run TestA"
	filtered.Shards = 1
	ran, err := ci.Build(filtered)
	if err != nil {
		t.Fatal(err)
	}
	if ran.WholeTests || ran.TestEstimatesMS != nil {
		t.Fatalf("whole %v estimates %v when the flags already select tests", ran.WholeTests, ran.TestEstimatesMS)
	}
}

func TestTestEstimatesDoNotChangeTheDigest(t *testing.T) {
	in := ci.Input{Task: "test", Identity: identity, Shards: 1, CutTests: true,
		Packages: []string{"m/pair"},
		Declared: decl(map[string][]string{"m/pair": {"TestA", "TestB"}}),
		Times:    times(t, map[string]int64{"m/pair TestA": 40, "m/pair TestB": 60})}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.TestEstimatesMS["m/pair"]["TestA"] != 40 {
		t.Fatalf("estimates %v", p.TestEstimatesMS)
	}
	other := p
	other.TestEstimatesMS = map[string]map[string]int64{"m/pair": {"TestA": 1, "TestB": 2}}
	if other.Digest != p.Digest {
		t.Fatalf("digest %s and %s differ with only test estimates changed", p.Digest, other.Digest)
	}
	for _, plan := range []ci.Plan{p, other} {
		data, err := plan.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ci.ParsePlan(data); err != nil {
			t.Fatalf("ParsePlan: %v", err)
		}
	}
}
