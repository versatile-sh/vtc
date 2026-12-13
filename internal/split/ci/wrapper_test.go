package ci_test

import (
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func TestWrapperCommandPassesTheSameWordsAsGoTestAfterTheSeparator(t *testing.T) {
	inv := ci.Invocation{Packages: []string{"example.com/m/a", "example.com/m/b"}, Run: "^(TestA|TestB)$", P: 2}
	got := inv.WrapperCommand([]string{".bin/vxtest", "--all"}, "-count=1 -race", "-coverprofile=c.out")
	want := ".bin/vxtest --all example.com/m/a example.com/m/b -- -json -count=1 -race -p 2 -run '^(TestA|TestB)$' -coverprofile=c.out"
	if got != want {
		t.Fatalf("WrapperCommand =\n%s\nwant\n%s", got, want)
	}
	goCmd := inv.Command("-count=1 -race", "-coverprofile=c.out")
	if rest := strings.TrimPrefix(goCmd, "go test "); !strings.HasPrefix(rest, "-json -count=1 -race -p 2 -run '^(TestA|TestB)$' -coverprofile=c.out ") {
		t.Fatalf("Command = %s, its go test words differ from the wrapper's", goCmd)
	}
}

func TestIdentityDiffNamesTheRunner(t *testing.T) {
	a, b := ci.Identity{Tree: "t", Runner: "vxtest -all"}, ci.Identity{Tree: "t"}
	if d := b.Diff(a); len(d) != 1 || !strings.HasPrefix(d[0], "runner:") {
		t.Fatalf("Diff = %v, want one runner difference", d)
	}
	if d := a.Diff(a); len(d) != 0 {
		t.Fatalf("Diff = %v, want none", d)
	}
}
