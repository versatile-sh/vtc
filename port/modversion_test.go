package port_test

import (
	"os"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/port"
)

func TestGoModVersionsMatchGoMod(t *testing.T) {
	data, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for path, version := range port.GoModVersions {
		if !strings.Contains(string(data), path+" "+version) {
			t.Fatalf("go.mod does not require %s %s: update port.GoModVersions with the bump", path, version)
		}
	}
	if v := port.ModuleVersion("example.invalid/none"); v != "unknown" {
		t.Fatalf("an unlisted module: %q", v)
	}
}
