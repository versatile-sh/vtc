package insight_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/insight"
)

func TestPromptIsACompactBriefWithFindingsAndPaths(t *testing.T) {
	var b bytes.Buffer
	if err := insight.WritePrompt(&b, analyze(), ".shinsoku/profile/run-4", []string{"m_a.cpu.pprof"}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"Full report: .shinsoku/profile/run-4/report.md",
		"1. [slow-tests] m/a.TestBig, m/b.TestS1, m/b.TestS2: 3 slow tests take 55% of the test time",
		"Profiles (read with go tool pprof -top <file>): .shinsoku/profile/run-4/m_a.cpu.pprof.",
		"Slowest tests: m/a.TestBig 12s",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prompt lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "\n") > 20 || strings.Contains(out, planted) {
		t.Fatalf("prompt is not compact or holds a secret:\n%s", out)
	}
	if strings.Contains(out, "6. [") {
		t.Fatalf("prompt lists more than %d findings:\n%s", insight.PromptFindings, out)
	}
}
