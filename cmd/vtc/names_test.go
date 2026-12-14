package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBothCommandNamesRun(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go tool not on PATH: %v", err)
	}
	dir := t.TempDir()
	var outputs []string
	for _, name := range []string{"vtc", "shinsoku"} {
		bin := filepath.Join(dir, name)
		if out, err := exec.Command(goTool, "build", "-o", bin, "github.com/versatile-sh/vtc/cmd/"+name).CombinedOutput(); err != nil {
			t.Fatalf("build cmd/%s: %v\n%s", name, err, out)
		}
		out, err := exec.Command(bin, "--version").Output()
		if err != nil {
			t.Fatalf("%s --version: %v", name, err)
		}
		outputs = append(outputs, string(out))
	}
	if outputs[0] != outputs[1] || outputs[0] == "" {
		t.Fatalf("vtc and shinsoku print different versions: %q and %q", outputs[0], outputs[1])
	}
}
