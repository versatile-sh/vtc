//go:build unix

package gotest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/splitter/gotest"
)

func TestGoRunThroughASymlinkReportsTheSymlinkedPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/link\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	out, err := gotest.CLI{Environ: append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off")}.Run(t.Context(), link, "go", "env", "GOMOD")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(out)), filepath.Join(link, "go.mod"); got != want {
		t.Fatalf("go env GOMOD = %q, want %q: go resolved the symlink, so its paths miss the run's root", got, want)
	}
}
