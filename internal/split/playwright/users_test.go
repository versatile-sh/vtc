package playwright_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func reachAfter(t *testing.T, files map[string]string, changed string) playwright.Reach {
	t.Helper()
	root := reachTree(t)
	files = maps.Clone(files)
	files["node_modules/@playwright/test/package.json"] = `{"name":"@playwright/test","main":"index.js"}`
	files["node_modules/@playwright/test/index.js"] = "module.exports = {}\n"
	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tests, err := playwright.New(reachRunner{root: root})
	if err != nil {
		t.Fatal(err)
	}
	reach, err := tests.Reached(t.Context(), root, nil, "base", []string{filepath.Join(root, filepath.FromSlash(changed))}, playwright.Graph{})
	if err != nil {
		t.Fatal(err)
	}
	return reach
}

func TestAHelperAServerScriptUsesTooRunsEveryTest(t *testing.T) {
	reach := reachAfter(t, map[string]string{
		"tests/mock.js": "const { login } = require('./helpers/login');\n",
	}, "tests/helpers/login.ts")
	if !reach.All || !strings.Contains(reach.Reason, "tests/mock.js") {
		t.Fatalf("the server tests/mock.js uses the helper, and only %d tests run: %q", len(reach.Listing.Tests), reach.Reason)
	}
}

func TestAHelperTheConfigNamesRunsEveryTest(t *testing.T) {
	reach := reachAfter(t, map[string]string{"playwright.config.ts": "export default { reporter: './tests/helpers/login' }\n"}, "tests/helpers/login.ts")
	if !reach.All || !strings.Contains(reach.Reason, "names login.ts") {
		t.Fatalf("the config names the helper, and only %d tests run: %q", len(reach.Listing.Tests), reach.Reason)
	}
}

func TestASpecThatCanReadFilesRunsWithEveryChangedHelper(t *testing.T) {
	for name, text := range map[string]string{
		"node:fs":        "import { readFileSync } from 'node:fs'\n",
		"child_process":  "import { execSync } from 'child_process'\n",
		"createRequire":  "import { createRequire } from 'module'\n",
		"through a page": "import { test } from '@playwright/test'\ntest('x', async ({ page }) => { await page.addInitScript({ path: 'tests/helpers/login.ts' }) })\n",
		"computed":       "const m = await import(process.env.WHICH)\n",
	} {
		t.Run(name, func(t *testing.T) {
			reach := reachAfter(t, map[string]string{"tests/c.spec.ts": text}, "tests/helpers/login.ts")
			files := make([]string, len(reach.Listing.Tests))
			for i, test := range reach.Listing.Tests {
				files[i] = test.File
			}
			if !reach.All && !slices.Contains(files, "c.spec.ts") {
				t.Fatalf("c.spec.ts may read the helper and does not run: %q", files)
			}
			if !reach.All && slices.Contains(files, "setup.spec.ts") {
				t.Fatalf("a spec with plain imports runs: %q", files)
			}
		})
	}
}

func TestAChangedSpecStillRunsAlone(t *testing.T) {
	reach := reachAfter(t, map[string]string{"tests/c.spec.ts": "import { readFileSync } from 'node:fs'\n"}, "tests/b.spec.ts")
	if reach.All || len(reach.Listing.Tests) != 1 || reach.Listing.Tests[0].File != "b.spec.ts" {
		t.Fatalf("reach %+v, want b.spec.ts alone", reach)
	}
}
