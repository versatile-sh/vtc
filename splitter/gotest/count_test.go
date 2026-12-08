package gotest_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

func countModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	big := "package big\n\nimport \"testing\"\n\n"
	for _, name := range []string{"A", "B", "C", "D", "E", "F"} {
		big += "func Test" + name + "(t *testing.T) {}\n"
	}
	big += "func TestFails(t *testing.T) { t.Fatal(\"boom\") }\n"
	files := map[string]string{
		"go.mod":            "module example.com/k\n\ngo 1.21\n",
		"big/big_test.go":   big,
		"s1/s1_test.go":     "package s1\n\nimport \"testing\"\n\nfunc TestS1(t *testing.T) {}\n",
		"s2/s2_test.go":     "package s2\n\nimport \"testing\"\n\nfunc TestS2(t *testing.T) {}\n",
		"late/late_test.go": "package late\n\nimport \"testing\"\n\nfunc TestLate(t *testing.T) {}\n",
	}
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestAShardCountCutsTheDominantPackageIntoExactlyThatManyShardsThatRunEverything(t *testing.T) {
	dir := countModule(t)
	environ := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	s := port.Step{ID: "test", Run: []string{"go test -count=1 ./..."}, Split: &port.Split{By: gotest.Name, Shards: 3,
		Options: map[string][]string{"flags": {"-count=1"}, "tests": {"true"}, "min": {"1h"}}}}
	times := map[string]time.Duration{"example.com/k/big": 7 * time.Second, "example.com/k/s1": time.Second, "example.com/k/s2": time.Second, "example.com/k/late": time.Second}
	for _, name := range []string{"A", "B", "C", "D", "E", "F", "Fails"} {
		times["example.com/k/big Test"+name] = time.Second
	}
	req := port.SplitRequest{Step: s, Root: dir, Times: times}
	p, err := gotest.Splitter{Runner: gotest.CLI{Environ: environ}}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 3 || len(p.Cut) != 1 || p.Cut[0] != "example.com/k/big" {
		t.Fatalf("%d shards, cut %v, note %q: want exactly 3 shards with the dominant package cut, min not refusing an explicit count", len(p.Shards), p.Cut, p.Note)
	}
	req.Units, req.Cut = p.Units, p.Cut
	var ran []port.ShardResults
	failed := 0
	for i, sh := range p.Shards {
		if len(sh.Run) != 1 {
			t.Fatalf("shard %d runs %d commands, want one that writes one stream", i, len(sh.Run))
		}
		out := filepath.Join(t.TempDir(), "results.json")
		cmd := exec.CommandContext(t.Context(), "sh", "-c", sh.Run[0])
		cmd.Dir, cmd.Env = dir, append(environ, "SHINSOKU_RESULTS="+out)
		if err := cmd.Run(); err != nil {
			failed++
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		got, err := gotest.Splitter{}.Read(bytes.NewReader(data), nil)
		if err != nil {
			t.Fatal(err)
		}
		ran = append(ran, got)
	}
	if failed != 1 {
		t.Fatalf("%d shards failed, want only the one running TestFails", failed)
	}
	if err := (gotest.Splitter{}).Check(t.Context(), req, ran); err != nil {
		t.Fatalf("every listed package and test ran exactly once, even after a failing command in a shard: %v", err)
	}
	again, err := gotest.Splitter{Runner: gotest.CLI{Environ: environ}}.Verify(t.Context(), req)
	if err != nil || strings.Join(commands(again), "\n") != strings.Join(commands(p), "\n") {
		t.Fatalf("verify %v: want the same shards, each package and test once", err)
	}
}

func TestOverheadMustBeAPositiveDuration(t *testing.T) {
	for _, v := range []string{"0s", "-1ms", "fast"} {
		s := step(port.Split{Shards: 2})
		s.Split.Options["overhead"] = []string{v}
		if _, err := (gotest.Splitter{}).Whole(s); err == nil || !strings.Contains(err.Error(), "overhead") {
			t.Errorf("overhead %q: err %v, want it refused", v, err)
		}
	}
	s := step(port.Split{Shards: 2})
	s.Split.Options["overhead"] = []string{"250ms"}
	if _, err := (gotest.Splitter{}).Whole(s); err != nil {
		t.Fatalf("overhead 250ms: %v", err)
	}
}

func TestTheLearnedOverheadDecidesUnlessTheStepSetsOne(t *testing.T) {
	dir := countModule(t)
	environ := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	times := map[string]time.Duration{"example.com/k/big": 7 * time.Second, "example.com/k/s1": time.Second, "example.com/k/s2": time.Second, "example.com/k/late": time.Second}
	for _, name := range []string{"A", "B", "C", "D", "E", "F", "Fails"} {
		times["example.com/k/big Test"+name] = time.Second
	}
	plan := func(learned time.Duration, option string) port.SplitPlan {
		t.Helper()
		opts := map[string][]string{"flags": {"-count=1"}, "tests": {"true"}}
		if option != "" {
			opts["overhead"] = []string{option}
		}
		s := port.Step{ID: "test", Run: []string{"go test -count=1 ./..."}, Split: &port.Split{By: gotest.Name, Shards: 2, Options: opts}}
		p, err := gotest.Splitter{Runner: gotest.CLI{Environ: environ}}.Plan(t.Context(), port.SplitRequest{Step: s, Root: dir, Times: times, Overhead: learned})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := plan(0, ""); len(p.Cut) != 1 {
		t.Fatalf("cut %v with the default overhead, want the 7s package cut", p.Cut)
	}
	if p := plan(time.Minute, ""); len(p.Cut) != 0 {
		t.Fatalf("cut %v with a learned 1m overhead, want packages whole", p.Cut)
	}
	if p := plan(time.Minute, "10ms"); len(p.Cut) != 1 {
		t.Fatalf("cut %v: the step's own overhead wins over the learned one", p.Cut)
	}
}
