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

func TestAPlaceForTheJSONReportDoesNotTakeTheListing(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "node_modules", ".bin", "playwright")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$PLAYWRIGHT_JSON_OUTPUT_FILE|$VTC_LISTED_PLAYWRIGHT_JSON_OUTPUT_FILE\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := playwright.ExecEnv([]string{"PLAYWRIGHT_JSON_OUTPUT_FILE=r.json", "PATH=" + os.Getenv("PATH")})
	for args, want := range map[string]string{"--list": "|r.json\n", "--reporter=json": "r.json|\n"} {
		out, err := run.Run(t.Context(), dir, "npx", "playwright", "test", args)
		if err != nil || string(out) != want {
			t.Errorf("%s: Playwright sees %q, %v; want %q", args, out, err, want)
		}
	}
}
