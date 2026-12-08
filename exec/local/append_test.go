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

func TestTwoExecutionsOnOneLogKeepBothOutputs(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "shared.log")
	for _, word := range []string{"firstrun", "second"} {
		inv := port.Invocation{Step: port.Step{ID: word, Run: []string{"echo " + word}}, Dir: dir, Log: logPath, TmpDir: filepath.Join(dir, "tmp", word)}
		if out := (local.Executor{Environ: os.Environ()}).Execute(t.Context(), inv); out.Status != schema.StatusPassed {
			t.Fatalf("%s: outcome %+v", word, out)
		}
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	for _, want := range []string{"$ echo firstrun", "firstrun", "$ echo second", "second"} {
		if !strings.Contains(log, want) {
			t.Fatalf("log lacks %q:\n%s", want, log)
		}
	}
	if strings.Index(log, "$ echo firstrun") > strings.Index(log, "$ echo second") {
		t.Fatalf("log out of order:\n%s", log)
	}
}
