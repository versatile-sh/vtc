//go:build linux

package local_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/exec/local"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func TestInheritTmpLeavesTMPDIRAndItsFolderAlone(t *testing.T) {
	runner := t.TempDir()
	marker := filepath.Join(runner, "keep")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	inv := invocation(t, port.Step{ID: "a", Run: []string{`echo "$TMPDIR"`}})
	inv.InheritTmp = true
	out := local.Executor{Environ: []string{"TMPDIR=" + runner, "PATH=" + os.Getenv("PATH")}}.Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed {
		t.Fatalf("outcome %+v", out)
	}
	if log := readLog(t, inv); !strings.Contains(log, "\n"+runner+"\n") {
		t.Fatalf("log %q, want TMPDIR %s", log, runner)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the runner's TMPDIR was emptied: %v", err)
	}
	if _, err := os.Stat(inv.TmpDir); err == nil {
		t.Fatalf("%s was created though TMPDIR is inherited", inv.TmpDir)
	}
}
