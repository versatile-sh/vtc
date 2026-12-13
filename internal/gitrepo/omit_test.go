package gitrepo_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/gitrepo"
)

func TestOmitKeepsReportPathsOutOfTheTreeHashAndTheDirtyMark(t *testing.T) {
	engines := map[string]gitrepo.Repo{
		"git":    {},
		"native": {Now: time.Now, Environ: os.Environ()},
	}
	for name, base := range engines {
		t.Run(name, func(t *testing.T) {
			dir := committed(t, map[string]string{"root.txt": "r\n", "sub/a.go": "package a\n", "sub/junit.xml": "old\n"})
			sub := filepath.Join(dir, "sub")
			omitting := base
			omitting.Omit = []string{"junit.xml", "summary.md", "reports"}
			clean, ok := omitting.Head(t.Context(), sub)
			if !ok || clean.Tree == "" || clean.Dirty {
				t.Fatalf("clean tree: %+v", clean)
			}
			write(t, dir, map[string]string{"sub/junit.xml": "new\n", "sub/summary.md": "s\n", "sub/reports/deep/x.xml": "x\n"})
			got, ok := omitting.Head(t.Context(), sub)
			if !ok || got.Tree != clean.Tree || got.Dirty {
				t.Fatalf("with the reports omitted: %+v, want the clean tree %q", got, clean.Tree)
			}
			plain, _ := base.Head(t.Context(), sub)
			if plain.Tree == clean.Tree || !plain.Dirty {
				t.Fatalf("without Omit the reports must count: %+v", plain)
			}
			write(t, dir, map[string]string{"sub/a.go": "package a\n\nvar X = 1\n"})
			edited, _ := omitting.Head(t.Context(), sub)
			if edited.Tree == clean.Tree {
				t.Fatal("a source edit must still change the tree hash")
			}
		})
	}
}
