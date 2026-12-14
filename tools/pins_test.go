package tools_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestTheVxtestBinaryIsBuiltFromTheCommitGoModPins(t *testing.T) {
	rev := regexp.MustCompile(`(?m)^VXTEST_REV = "([0-9a-f]{40})"$`).FindStringSubmatch(read(t, "../mise.toml"))
	pin := regexp.MustCompile(`(?m)github\.com/versatile-sh/vxc/test v\S*-([0-9a-f]{12})$`).FindStringSubmatch(read(t, "../go.mod"))
	if rev == nil || pin == nil {
		t.Fatalf("VXTEST_REV %v or the go.mod pin of vxc/test %v not found", rev, pin)
	}
	if !strings.HasPrefix(rev[1], pin[1]) {
		t.Fatalf("mise.toml VXTEST_REV %s is not the commit %s that go.mod pins for vxc/test, so a vxtest binary on PATH would run another engine than the one linked in", rev[1], pin[1])
	}
}

func TestTheVxcPinIsRecent(t *testing.T) {
	const maxAge = 10 * 24 * time.Hour
	pin := regexp.MustCompile(`(?m)github\.com/versatile-sh/vxc/test v\S*[-.](\d{14})-[0-9a-f]{12}\b`).FindStringSubmatch(read(t, "../go.mod"))
	if pin == nil {
		t.Fatal("the go.mod pin of vxc/test has no pseudo-version timestamp")
	}
	at, err := time.Parse("20060102150405", pin[1])
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(at); age > maxAge {
		t.Fatalf("go.mod pins vxc/test from %s, %d days old: the in-process engine lags vxc main. Bump it (AGENTS.md, Bumping vxc)", at.Format(time.DateOnly), int(age.Hours()/24))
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
