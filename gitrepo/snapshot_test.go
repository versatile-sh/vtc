package gitrepo_test

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/versatile-sh/shinsoku/gitrepo"
)

func TestSnapshotDigestsEveryFileTheTreeHashReadsRelativeToTheProject(t *testing.T) {
	dir := committed(t, map[string]string{".gitignore": "*.log\ngen.go\n", "root.txt": "r\n", "sub/a.go": "package a\n", "sub/x.log": "ignored\n"})
	write(t, dir, map[string]string{"sub/new.txt": "untracked\n", "sub/gen.go": "package a\n", "sub/.shinsoku/runs/r": "state\n"})
	sub := filepath.Join(dir, "sub")
	git, files, ok := gitrepo.Repo{}.Snapshot(t.Context(), sub)
	if !ok || git.Tree == "" || git.Tree != treeOf(t, sub) {
		t.Fatalf("snapshot tree %q, head tree %q", git.Tree, treeOf(t, sub))
	}
	want := []string{"../.gitignore", "../root.txt", "a.go", "gen.go", "new.txt"}
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
		t.Fatalf("paths %v, want %v", got, want)
	}
	before := files["a.go"]
	write(t, dir, map[string]string{"sub/a.go": "package a\n\nvar X = 1\n"})
	_, after, _ := gitrepo.Repo{}.Snapshot(t.Context(), sub)
	if before == "" || after["a.go"] == before || after["../root.txt"] != files["../root.txt"] {
		t.Fatalf("an edit changes the digest of that file only: %q then %q", before, after["a.go"])
	}
}
