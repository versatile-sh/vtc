package gitrepo_test

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/gitrepo"
)

func TestSnapshotDigestsEveryFileTheTreeHashReadsRelativeToTheProject(t *testing.T) {
	dir := committed(t, map[string]string{".gitignore": "*.log\ngen.go\nout/\n", "root.txt": "r\n", "sub/a.go": "package a\n"})
	write(t, dir, map[string]string{"sub/new.txt": "untracked\n", "sub/gen.go": "package a\n", "sub/x.log": "ignored\n", "sub/out/deep/g.go": "package g\n", "local.log": "l\n", "sub/.shinsoku/runs/r": "state\n"})
	sub := filepath.Join(dir, "sub")
	git, files, ok := gitrepo.Repo{}.Snapshot(t.Context(), sub)
	if !ok || git.Tree == "" || git.Tree != treeOf(t, sub) {
		t.Fatalf("snapshot tree %q, head tree %q", git.Tree, treeOf(t, sub))
	}
	want := []string{"../.gitignore", "../local.log", "../root.txt", "a.go", "gen.go", "new.txt", "out/deep/g.go", "x.log"}
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
		t.Fatalf("paths %v, want %v", got, want)
	}
	before := files["a.go"]
	write(t, dir, map[string]string{"sub/a.go": "package a\n\nvar X = 1\n"})
	_, after, _ := gitrepo.Repo{}.Snapshot(t.Context(), sub)
	if before == "" || after["a.go"] == before || after["../root.txt"] != files["../root.txt"] {
		t.Fatalf("an edit changes the digest of that file only: %q then %q", before, after["a.go"])
	}
	write(t, dir, map[string]string{"sub/out/deep/g.go": "package g\n\nvar X = 2\n", "local.log": "changed, longer\n"})
	_, again, _ := gitrepo.Repo{}.Snapshot(t.Context(), sub)
	if again["out/deep/g.go"] == after["out/deep/g.go"] || again["../local.log"] == after["../local.log"] {
		t.Fatalf("a file in an ignored folder and an ignored file must show their edits: %q %q", again["out/deep/g.go"], again["../local.log"])
	}
}
