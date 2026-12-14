package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBothCommandNamesRunTheSameProgram(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go tool not on PATH: %v", err)
	}
	dir := t.TempDir()
	names := []string{"vtc", "shinsoku"}
	bins := make([]string, len(names))
	for i, name := range names {
		bins[i] = filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			bins[i] += ".exe"
		}
		if out, err := exec.Command(goTool, "build", "-o", bins[i], "github.com/versatile-sh/vtc/cmd/"+name).CombinedOutput(); err != nil {
			t.Fatalf("build cmd/%s: %v\n%s", name, err, out)
		}
	}
	for _, args := range [][]string{{"--version"}, {"schema"}, {"help", "run"}, {"no-such-command"}} {
		var outputs [2]string
		var exits [2]int
		for i, bin := range bins {
			cmd := exec.Command(bin, args...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			outputs[i] = string(out)
			if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
				exits[i] = exit.ExitCode()
			} else if err != nil {
				t.Fatalf("%s %v: %v", names[i], args, err)
			}
		}
		if outputs[0] == "" {
			t.Errorf("vtc %v printed nothing", args)
		}
		if outputs[0] != outputs[1] || exits[0] != exits[1] {
			t.Errorf("%v differs between vtc and shinsoku: exit %d and %d, output %q and %q", args, exits[0], exits[1], outputs[0], outputs[1])
		}
	}
}
