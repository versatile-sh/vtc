package shinsoku_test

import (
	"testing"

	shinsoku "github.com/versatile-sh/shinsoku"
)

func TestModuleVersionReadsTheVxcModuleFromGoMod(t *testing.T) {
	got := shinsoku.ModuleVersion("github.com/versatile-sh/vxc/test")
	if got == "" || got == "unknown" {
		t.Fatalf("version %q", got)
	}
	if v := shinsoku.ModuleVersion("example.invalid/none"); v != "unknown" {
		t.Fatalf("an unlisted module: %q", v)
	}
}
