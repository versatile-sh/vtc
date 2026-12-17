//go:build unix

package playwright_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestAWebServerFindsItsProgramAsUnderNpx(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "apps", "web")
	for path, text := range map[string]string{
		filepath.Join(dir, "node_modules", ".bin", "playwright"): "#!/bin/sh\nmy-serve\n",
		filepath.Join(root, "node_modules", ".bin", "my-serve"):  "#!/bin/sh\necho served\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	code, err := playwright.Execute(t.Context(), dir, []string{"PATH=/usr/bin:/bin"}, []string{"npx", "playwright", "test"}, &log)
	if err != nil || code != 0 || strings.TrimSpace(log.String()) != "served" {
		t.Fatalf("the server program of node_modules/.bin: %d %v %q", code, err, log.String())
	}
}
