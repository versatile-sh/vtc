package cover_test

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
)

const specTemplate = `import { test, expect } from '@playwright/test';

test('loads %[1]s', async ({ page }) => {
  await page.route('http://app.test/**', async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/main.js') {
      await route.fulfill({ contentType: 'text/javascript', body: 'window.loaded = 1;\n//# sourceMappingURL=data:application/json;base64,%[2]s' });
    } else {
      await route.fulfill({ contentType: 'text/html', body: '<script src="/main.js"></script>' });
    }
  });
  await page.goto('http://app.test/');
  expect(await page.evaluate(() => (window as any).loaded)).toBe(1);
});
`

func TestCollectorRecordsTheSourcesEachSpecLoadedInARealBrowser(t *testing.T) {
	if testing.Short() || os.Getenv("SHINSOKU_PLAYWRIGHT_E2E") != "1" {
		t.Skip("SHINSOKU_PLAYWRIGHT_E2E is not 1: skipping the Playwright install")
	}
	dir := browserProject(t)
	for name, source := range map[string]string{"one": "../src/one.ts", "two": "../src/two.ts"} {
		m := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(`{"version":3,"sources":[%q],"mappings":"AAAA"}`, source)))
		body := fmt.Sprintf(specTemplate, name, m)
		if err := os.WriteFile(filepath.Join(dir, "tests", name+".spec.ts"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script, err := cover.Preload(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(t.TempDir(), "raw")
	run := exec.CommandContext(t.Context(), "npx", "playwright", "test", "--project=alpha", "--workers=2", "tests/one.spec.ts", "tests/two.spec.ts")
	run.Dir, run.Env = dir, cover.Environ(os.Environ(), script, raw)
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("playwright test: %v\n%s", err, out)
	}
	got, err := cover.Learn(dir, []string{raw})
	if err != nil || got.Reason != "" {
		notes, _ := os.ReadFile(filepath.Join(raw, "notes.log"))
		t.Fatalf("learn: %+v, %v; notes: %q", got, err, notes)
	}
	for name, want := range map[string]string{"one": "src/one.ts", "two": "src/two.ts"} {
		ids := got.Specs[filepath.Join(dir, "tests", name+".spec.ts")]
		if !slices.Contains(ids, want) {
			t.Errorf("spec %s: sources %v, want %s among them (all: %v)", name, ids, want, got.Specs)
		}
	}
	other := got.Specs[filepath.Join(dir, "tests", "one.spec.ts")]
	if slices.Contains(other, "src/two.ts") {
		t.Errorf("spec one was given the source of spec two: %v", other)
	}
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.Walk(from, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func browserProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	copyTree(t, filepath.Join("..", "testdata", "project"), dir)
	install := exec.CommandContext(t.Context(), "npm", "ci", "--no-fund", "--no-audit")
	install.Dir = dir
	install.Env = append(os.Environ(), "PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1")
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("npm ci: %v\n%s", err, out)
	}
	return dir
}

func collect(t *testing.T, dir string, specs ...string) cover.Learned {
	t.Helper()
	return collectFrom(t, dir, nil, specs...)
}

func collectFrom(t *testing.T, dir string, origins []string, specs ...string) cover.Learned {
	t.Helper()
	script, err := cover.Preload(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(t.TempDir(), "raw")
	args := append([]string{"playwright", "test", "--project=alpha", "--workers=1"}, specs...)
	run := exec.CommandContext(t.Context(), "npx", args...)
	run.Dir, run.Env = dir, cover.Environ(os.Environ(), script, raw, origins...)
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("playwright test: %v\n%s", err, out)
	}
	got, err := cover.Learn(dir, []string{raw})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

const routedSpec = `import { test, expect } from '@playwright/test';

test('%[1]s', async ({ page }) => {
  await page.route('http://**/**', async (route) => {
    const url = new URL(route.request().url());
    if (url.pathname === '/main.js') {
      await route.fulfill({ contentType: 'text/javascript', body: 'window.loaded = 1;\n%[2]s' });
    } else if (url.pathname === '/missing.js.map') {
      await route.fulfill({ status: 404, body: 'gone' });
    } else {
      await route.fulfill({ contentType: 'text/html', body: '%[3]s' });
    }
  });
  await page.goto('http://app.test/');
  expect(await page.evaluate(() => (window as any).loaded)).toBe(1);
});
`

func TestCollectorLeavesNoRecordForWhatItCannotSeeWholeInARealBrowser(t *testing.T) {
	if testing.Short() || os.Getenv("SHINSOKU_PLAYWRIGHT_E2E") != "1" {
		t.Skip("SHINSOKU_PLAYWRIGHT_E2E is not 1: skipping the Playwright install")
	}
	dir := browserProject(t)
	good := "//# sourceMappingURL=data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(`{"version":3,"sources":["../src/one.ts"],"mappings":"AAAA"}`))
	cases := map[string][2]string{
		"control": {good, `<script src="/main.js"></script>`},
		"badmap":  {"//# sourceMappingURL=http://app.test/missing.js.map", `<script src="/main.js"></script>`},
		"frame":   {good, `<script src="/main.js"></script><iframe src="http://other.test/"></iframe>`},
	}
	for name, c := range cases {
		body := fmt.Sprintf(routedSpec, name, c[0], c[1])
		if err := os.WriteFile(filepath.Join(dir, "tests", name+".spec.ts"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := collect(t, dir, "tests/control.spec.ts", "tests/badmap.spec.ts", "tests/frame.spec.ts")
	if got.Reason != "" {
		t.Fatalf("learn: %+v", got)
	}
	if _, ok := got.Specs[filepath.Join(dir, "tests", "control.spec.ts")]; !ok {
		t.Errorf("the control spec left no record: %v", got.Specs)
	}
	for _, name := range []string{"badmap", "frame"} {
		if ids, ok := got.Specs[filepath.Join(dir, "tests", name+".spec.ts")]; ok {
			t.Errorf("spec %s was recorded as clean with %v", name, ids)
		}
	}
}

func TestCollectorRefusesARunWhereAPageOutlivesItsSpecInARealBrowser(t *testing.T) {
	if testing.Short() || os.Getenv("SHINSOKU_PLAYWRIGHT_E2E") != "1" {
		t.Skip("SHINSOKU_PLAYWRIGHT_E2E is not 1: skipping the Playwright install")
	}
	dir := browserProject(t)
	open := `import { test } from '@playwright/test';

test('opens', async ({ browser }) => {
  (globalThis as any).kept = await browser.newPage();
  await (globalThis as any).kept.setContent('<p>kept</p>');
});
`
	closeIt := `import { test } from '@playwright/test';

test('closes', async () => {
  await (globalThis as any).kept.close();
});
`
	for name, body := range map[string]string{"a-open": open, "b-close": closeIt} {
		if err := os.WriteFile(filepath.Join(dir, "tests", name+".spec.ts"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := collect(t, dir, "tests/a-open.spec.ts", "tests/b-close.spec.ts")
	if got.Reason == "" || len(got.Specs) != 0 {
		t.Fatalf("a page used by two specs must leave nothing to learn: %+v", got)
	}
}

func TestCollectorTreatsOnlyAPublicFrameOutsideTheApplicationOriginsAsForeignInARealBrowser(t *testing.T) {
	if testing.Short() || os.Getenv("SHINSOKU_PLAYWRIGHT_E2E") != "1" {
		t.Skip("SHINSOKU_PLAYWRIGHT_E2E is not 1: skipping the Playwright install")
	}
	dir := browserProject(t)
	good := "//# sourceMappingURL=data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(`{"version":3,"sources":["../src/one.ts"],"mappings":"AAAA"}`))
	frames := map[string]string{
		"public":   "http://widgets.example.com/",
		"sibling":  "http://other.test/",
		"loopback": "http://127.0.0.1:9/",
		"private":  "http://192.168.1.20/",
		"appnamed": "http://other.test/",
	}
	for name, src := range frames {
		body := fmt.Sprintf(routedSpec, name, good, `<script src="/main.js"></script><iframe src="`+src+`"></iframe>`)
		if err := os.WriteFile(filepath.Join(dir, "tests", name+".spec.ts"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	origins := []string{"http://app.test"}
	got := collectFrom(t, dir, origins, "tests/public.spec.ts", "tests/sibling.spec.ts", "tests/loopback.spec.ts", "tests/private.spec.ts")
	if _, ok := got.Specs[filepath.Join(dir, "tests", "public.spec.ts")]; !ok {
		t.Errorf("a public frame outside the application origins left no clean record: %+v", got)
	}
	for _, name := range []string{"sibling", "loopback", "private"} {
		if ids, ok := got.Specs[filepath.Join(dir, "tests", name+".spec.ts")]; ok {
			t.Errorf("a local frame not named in the config was recorded as clean (%s) with %v", name, ids)
		}
	}
	named := collectFrom(t, dir, []string{"http://app.test", "http://other.test"}, "tests/appnamed.spec.ts")
	if _, ok := named.Specs[filepath.Join(dir, "tests", "appnamed.spec.ts")]; ok {
		t.Errorf("a frame on an application origin was recorded as clean")
	}
}
