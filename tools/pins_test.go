package tools_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	fixturePin  = regexp.MustCompile(`(?m)^pin (\S+) (\S+) ([0-9a-f]{40})$`)
	workflowPin = regexp.MustCompile(`\b([a-z]+):([\w.-]+/[\w.-]+):([0-9a-f]{40})\b`)
)

func TestShardBenchFetchesTheCommitsTheFixturesPin(t *testing.T) {
	fixtures := read(t, "bench/fixtures.sh")
	workflow := read(t, "../.github/workflows/shard-bench.yml")
	var want, got []string
	for _, m := range fixturePin.FindAllStringSubmatch(fixtures, -1) {
		want = append(want, m[1]+":"+m[2]+":"+m[3])
	}
	for _, m := range workflowPin.FindAllStringSubmatch(workflow, -1) {
		got = append(got, m[1]+":"+m[2]+":"+m[3])
	}
	slices.Sort(want)
	slices.Sort(got)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("shard-bench.yml pins %v, fixtures.sh pins %v", got, want)
	}
	if strings.Contains(workflow, "git clone") {
		t.Fatal("shard-bench.yml clones a project tip instead of fetching its pinned commit")
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
