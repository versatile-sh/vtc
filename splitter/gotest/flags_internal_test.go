package gotest

import (
	"os/exec"
	"regexp"
	"slices"
	"testing"
)

func TestTheTestPrefixListIsWhatGoHelpTestflagDocuments(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "help", "testflag").Output()
	if err != nil {
		t.Fatalf("this test reads go help testflag: %v", err)
	}
	var documented []string
	for _, m := range regexp.MustCompile(`(?m)^\t-([a-z][a-zA-Z0-9]*)`).FindAllStringSubmatch(string(out), -1) {
		if !slices.Contains(documented, m[1]) {
			documented = append(documented, m[1])
		}
	}
	slices.Sort(documented)
	want := slices.Sorted(slices.Values(testFlags))
	if !slices.Equal(documented, want) {
		t.Fatalf("go help testflag documents %v, the test. prefix list holds %v", documented, want)
	}
}
