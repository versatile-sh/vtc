package tools_test

import (
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	fixturePin  = regexp.MustCompile(`(?m)^pin (\S+) (\S+) ([0-9a-f]{40})$`)
	workflowPin = regexp.MustCompile(`\b([a-z]+):([\w.-]+/[\w.-]+):([0-9a-f]{40})\b`)

	pseudoVersion = regexp.MustCompile(`[-.](\d{14})-([0-9a-f]{12})$`)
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
	rev := regexp.MustCompile(`(?m)^VXTEST_REV = "([0-9a-f]{40}|test/v\S+)"$`).FindStringSubmatch(read(t, "../mise.toml"))
	pin := regexp.MustCompile(`(?m)github\.com/versatile-sh/vxc/test v(\S+)$`).FindStringSubmatch(read(t, "../go.mod"))
	if rev == nil || pin == nil {
		t.Fatalf("VXTEST_REV %v or the go.mod pin of vxc/test %v not found", rev, pin)
	}
	want := "test/v" + pin[1]
	if m := pseudoVersion.FindStringSubmatch(pin[1]); m != nil {
		want = m[2]
	}
	if !strings.HasPrefix(rev[1], want) {
		t.Fatalf("mise.toml VXTEST_REV %s is not %s, what go.mod pins for vxc/test, so a vxtest binary on PATH would run another engine than the one linked in", rev[1], want)
	}
}

func TestTheVxcPinIsRecent(t *testing.T) {
	const maxAge = 10 * 24 * time.Hour
	if os.Getenv("CI") == "" || os.Getenv("GITHUB_REF_TYPE") == "tag" {
		t.Log("the age of the pin is checked in CI on branches: a release and its source keep the pin they shipped with")
		return
	}
	pin := regexp.MustCompile(`(?m)github\.com/versatile-sh/vxc/test v(\S+)$`).FindStringSubmatch(read(t, "../go.mod"))
	if pin == nil {
		t.Fatal("go.mod does not pin vxc/test")
	}
	m := pseudoVersion.FindStringSubmatch(pin[1])
	if m == nil {
		return
	}
	at, err := time.Parse("20060102150405", m[1])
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

func TestTheExampleWorkflowsBuildOneVtcCommitThatHasTheCommand(t *testing.T) {
	for _, c := range []struct {
		workflows []string
		file      string
	}{
		{[]string{"go", "jest", "playwright"}, "cmd/vtc/main.go"},
		{[]string{"cypress", "spec"}, "internal/split/spec/cypress_glob.go"},
	} {
		refs := map[string]bool{}
		for _, name := range c.workflows {
			for _, m := range regexp.MustCompile(`(?:VTC_REF: |deps-cache@)(\S+)`).FindAllStringSubmatch(read(t, "../examples/workflows/"+name+"-matrix.yml"), -1) {
				refs[m[1]] = true
			}
		}
		if len(refs) != 1 {
			t.Fatalf("the example workflows %v name the vtc commits %v, want one", c.workflows, refs)
		}
		for ref := range refs {
			if exec.CommandContext(t.Context(), "git", "cat-file", "-e", ref+"^{commit}").Run() != nil {
				t.Logf("this checkout does not hold %s (a shallow clone or a source archive)", ref)
				continue
			}
			if err := exec.CommandContext(t.Context(), "git", "cat-file", "-e", ref+":"+c.file).Run(); err != nil {
				t.Fatalf("the example workflows %v need %s, which the vtc commit %s does not have", c.workflows, c.file, ref)
			}
		}
	}
}
