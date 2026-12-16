package gotest_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/balance"
	"github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

func cutRequest(t *testing.T) (gotest.Splitter, port.SplitRequest) {
	t.Helper()
	environ := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	s := port.Step{ID: "test", Run: []string{"go test -count=1 ./..."}, Split: &port.Split{By: gotest.Name, Shards: 3,
		Options: map[string][]string{"flags": {"-count=1"}, "tests": {"true"}}}}
	times := map[string]time.Duration{"example.com/k/big": 7 * time.Second, "example.com/k/s1": time.Second, "example.com/k/s2": time.Second, "example.com/k/late": time.Second}
	for _, name := range []string{"A", "B", "C", "D", "E", "F", "Fails"} {
		times["example.com/k/big Test"+name] = time.Second
	}
	return gotest.Splitter{Runner: gotest.CLI{Environ: environ}, Self: "/opt/vtc", Vxtest: onHand},
		port.SplitRequest{Step: s, Root: countModule(t), Times: times, Fallback: 4, OneMachine: true, WarmBuild: true}
}

func TestOnOneMachineOneCommandLetsTheEngineCut(t *testing.T) {
	sp, req := cutRequest(t)
	p, err := sp.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got := commands(p); len(got) != 1 || !strings.HasPrefix(got[0], "/opt/vtc go-test "+gotest.EngineWord+" "+gotest.CutWord+" -json -count=1 example.com/k/big ") || strings.Contains(got[0], "-run") || len(p.Cut) != 0 {
		t.Fatalf("commands %q, cut %v, want one command that lets the engine cut", got, p.Cut)
	}
	for name, change := range map[string]func(*gotest.Splitter, *port.SplitRequest){
		"tests: false":      func(_ *gotest.Splitter, r *port.SplitRequest) { r.Step.Split.Options["tests"] = []string{"false"} },
		"local: shards":     func(_ *gotest.Splitter, r *port.SplitRequest) { r.Step.Split.Options["local"] = []string{"shards"} },
		"several machines":  func(_ *gotest.Splitter, r *port.SplitRequest) { r.OneMachine = false },
		"without an engine": func(s *gotest.Splitter, _ *port.SplitRequest) { s.Vxtest = missing },
	} {
		sp, req := cutRequest(t)
		change(&sp, &req)
		p, err := sp.Plan(t.Context(), req)
		if err != nil || strings.Contains(strings.Join(commands(p), " "), " "+gotest.CutWord+" ") {
			t.Errorf("%s: commands %q (%v), want none that lets the engine cut", name, commands(p), err)
		}
	}
}

func TestEveryTestOfAPackageTheEngineCutMustHaveRunOnce(t *testing.T) {
	sp, req := cutRequest(t)
	p, err := sp.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Units = p.Units
	began := time.Now().Add(time.Minute)
	ran := func(names ...string) []port.ShardResults {
		r := port.ShardResults{Way: &port.Way{Began: began, Cut: []port.CutPackage{{Name: "example.com/k/big", Processes: 2}}}}
		for _, u := range p.Units.All {
			r.Packages = append(r.Packages, port.TestResult{Name: u, Package: u, Result: "pass"})
		}
		for _, n := range names {
			r.Tests = append(r.Tests, port.TestResult{Name: "example.com/k/big." + n, Package: "example.com/k/big", Result: "pass"})
		}
		return []port.ShardResults{r}
	}
	all := []string{"TestA", "TestB", "TestC", "TestD", "TestE", "TestF", "TestFails"}
	if err := sp.Check(t.Context(), req, ran(all...)); err != nil {
		t.Fatalf("each test once: %v", err)
	}
	if err := sp.Check(t.Context(), req, ran(all[1:]...)); !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "big.TestA") {
		t.Fatalf("a test that did not run: %v", err)
	}
	if err := sp.Check(t.Context(), req, ran(append(all, "TestB")...)); !errors.Is(err, balance.ErrIncomplete) || !strings.Contains(err.Error(), "big.TestB") {
		t.Fatalf("a test that ran twice: %v", err)
	}
	began = time.Now().Add(-time.Minute)
	if err := sp.Check(t.Context(), req, ran(all[1:]...)); err != nil {
		t.Fatalf("a test added while the tests ran: %v", err)
	}
	if err := os.WriteFile(filepath.Join(req.Root, "big", "big_test.go"), []byte("package big\n\nfunc {"), 0o600); err != nil {
		t.Fatal(err)
	}
	began = time.Now().Add(time.Minute)
	if err := sp.Check(t.Context(), req, ran(all...)); err == nil {
		t.Fatal("tests that cannot be listed pass as complete")
	}
}

func TestReadWayTakesOnlyItsOwnDocument(t *testing.T) {
	results := filepath.Join(t.TempDir(), "test.json")
	write := func(s string) {
		if err := os.WriteFile(results+gotest.WaySuffix, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if gotest.ReadWay(results) != nil {
		t.Fatal("a way without a file")
	}
	for _, s := range []string{`{"schema":"vxtest.split/2","split":[{"package":"m/long","processes":4}]}`, `{"schema":"vxtest.split/1"}`, `{`} {
		if write(s); gotest.ReadWay(results) != nil {
			t.Fatalf("a way from %s", s)
		}
	}
	write(`{"schema":"vxtest.split/1","plain_seconds":7,"expected_seconds":3.5,"took_seconds":3.6,"split":[{"package":"m/long","processes":4,"recorded_seconds":6.9}]}`)
	w := gotest.ReadWay(results)
	if w == nil || w.Expected != 3500*time.Millisecond || len(w.Cut) != 1 || w.Cut[0] != (port.CutPackage{Name: "m/long", Processes: 4, Recorded: 6900 * time.Millisecond}) || time.Since(w.Began) < 3*time.Second {
		t.Fatalf("way %+v", w)
	}
}
