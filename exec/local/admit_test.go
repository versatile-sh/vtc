//go:build linux

package local_test

import (
	"os"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/exec/local"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

const echoAdmission = `echo "flag=[$SHINSOKU_TOOLEXEC] socket=${SHINSOKU_TOOL_ADMIT:+set}"`

func admissionLog(t *testing.T, run string, environ ...string) string {
	t.Helper()
	inv := invocation(t, port.Step{ID: "test", Run: []string{run}})
	environ = append(environ, "PATH="+os.Getenv("PATH"), "SHINSOKU_TOOLEXEC=-toolexec=/leaked", "SHINSOKU_TOOL_ADMIT=/leaked")
	out := local.Executor{Environ: environ, Self: "/opt/shinsoku"}.Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed {
		t.Fatalf("outcome %+v", out)
	}
	return readLog(t, inv)
}

func TestACommandThatAsksForToolAdmissionGetsTheFlagAndASocket(t *testing.T) {
	log := admissionLog(t, echoAdmission)
	if !strings.Contains(log, "flag=[-toolexec=/opt/shinsoku] socket=set\n") || !strings.Contains(log, "shinsoku: tool admission: 0 actions") {
		t.Fatalf("log:\n%s", log)
	}
}

func TestToolAdmissionStaysOffWhereItWasNotAskedOrGoflagsHasAToolexec(t *testing.T) {
	for name, log := range map[string]string{
		"not asked":         admissionLog(t, `echo "flag=[${SHINSOKU_TOOLEXEC-}] socket=${SHINSOKU_TOOL_ADMIT:+set}"`),
		"GOFLAGS -toolexec": admissionLog(t, echoAdmission, "GOFLAGS=-toolexec=/usr/bin/mine"),
	} {
		if !strings.Contains(log, "flag=[] socket=\n") || strings.Contains(log, "tool admission") {
			t.Errorf("%s: log:\n%s", name, log)
		}
	}
}
