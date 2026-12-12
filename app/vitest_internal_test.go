package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVitestWideningRunsEverythingWhenTheGraphCannotSeeTheChange(t *testing.T) {
	dir := t.TempDir()
	config := "export default { test: { setupFiles: ['./test/setup.ts'], globalSetup: \"./test/global.ts\" } }\n"
	if err := os.WriteFile(filepath.Join(dir, "vitest.config.ts"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		file string
		want string
	}{
		{"src/a.ts", ""},
		{"src/deep/a.tsx", ""},
		{"package.json", "lockfile or package manifest"},
		{"pnpm-lock.yaml", "lockfile or package manifest"},
		{"vitest.config.ts", "config"},
		{"packages/x/vite.config.mjs", "config"},
		{"tsconfig.base.json", "config"},
		{".github/workflows/ci.yml", "CI workflow"},
		{"src/__fixtures__/data.ts", "fixture"},
		{"src/fixtures/data.ts", "fixture"},
		{"testdata/in.ts", "fixture"},
		{"test/setup.ts", "setupFiles or globalSetup"},
		{"test/global.ts", "setupFiles or globalSetup"},
		{"src/style.css", "not a script"},
		{"README.md", "not a script"},
	}
	for _, c := range cases {
		full := filepath.Join(dir, filepath.FromSlash(c.file))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if c.file != "vitest.config.ts" {
			if err := os.WriteFile(full, []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		got := vitestWidening(dir, []string{c.file})
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want it to contain %q", c.file, got, c.want)
		}
	}
}

func TestVitestWideningRunsEverythingWhenTheSetupFilesAreAnExpression(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vitest.config.ts"), []byte("export default { test: { setupFiles: setups } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := vitestWidening(dir, []string{"src/a.ts"}); !strings.Contains(got, "by an expression") {
		t.Fatalf("got %q", got)
	}
	if got := vitestWidening(dir, nil); got != "" {
		t.Fatalf("no change widens nothing: %q", got)
	}
}

func TestVitestWideningReadsTheSetupFilesOfANestedConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "packages", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "packages", "x", "vitest.config.js"), []byte("export default { test: { setupFiles: ['./setup.js'] } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := vitestWidening(dir, []string{"packages/x/setup.js"}); !strings.Contains(got, "setupFiles or globalSetup") {
		t.Fatalf("got %q", got)
	}
}

func TestVitestWideningRunsEverythingWhenAScriptWasDeletedOrRenamed(t *testing.T) {
	dir := t.TempDir()
	if got := vitestWidening(dir, []string{"src/gone.ts"}); !strings.Contains(got, "deleted or renamed") {
		t.Fatalf("got %q", got)
	}
}

func TestRelativeToFallsBackToTheNextRootAndRefusesAFileOutsideAll(t *testing.T) {
	if rel, ok := relativeTo("/real/p/src/a.ts", "/other", "/real/p"); !ok || rel != "src/a.ts" {
		t.Fatalf("got %q %v", rel, ok)
	}
	if _, ok := relativeTo("/elsewhere/a.ts", "/real/p", "/link/p"); ok {
		t.Fatal("a file outside every root must be refused")
	}
}
