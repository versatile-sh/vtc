package app_test

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/tooladmit"
)

const suiteEnv = "SHINSOKU_TEST_SUITE"

func runAsShinsoku() {
	if len(os.Args) > 1 && (os.Args[1] == "go-test" || os.Args[1] == "learn-impact" || tooladmit.IsTool(os.Args[1]) && os.Getenv(tooladmit.SocketEnv) != "") {
		os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
	}
	if os.Getenv(suiteEnv) != "" {
		fmt.Fprintf(os.Stderr, "app.test was started by its own suite without a shinsoku command %q: refusing to run the suite again\n", os.Args[1:])
		os.Exit(app.ExitUsage)
	}
	if err := os.Setenv(suiteEnv, "1"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(app.ExitUsage)
	}
}

func TestTheTestBinaryStartedByItsOwnSuiteNeverRunsTheSuiteAgain(t *testing.T) {
	nested := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$")
	nested.Env = append(os.Environ(), suiteEnv+"=1")
	out, err := nested.CombinedOutput()
	if nested.ProcessState == nil || nested.ProcessState.ExitCode() != app.ExitUsage || !strings.Contains(string(out), "refusing to run the suite again") {
		t.Fatalf("a nested start must refuse before any test runs: %v\n%s", err, out)
	}
}

func TestTheTestBinaryStartedAsShinsokuGoTestRunsTheCommandNotTheSuite(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "go-test")
	cmd.Env = append(os.Environ(), suiteEnv+"=1")
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != app.ExitUsage || strings.Contains(string(out), "=== RUN") || !strings.Contains(string(out), "go-test needs the words of a go test command") {
		t.Fatalf("app.test go-test must run shinsoku go-test: %v\n%s", err, out)
	}
}
