package playwright_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/split/playwright"
	"github.com/versatile-sh/shinsoku/split/playwright/cover"
)

func plant(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func reachedServing(t *testing.T, root string, server map[string]any, specs map[string][]string, changed ...string) playwright.Reach {
	t.Helper()
	pw, err := playwright.New(reachRunner{root: root, server: server})
	if err != nil {
		t.Fatal(err)
	}
	abs := make([]string, len(changed))
	for i, c := range changed {
		abs[i] = filepath.Join(root, filepath.FromSlash(c))
	}
	cov := &playwright.Coverage{Map: cover.Map{Commit: "m", Specs: specs}, Root: root, Changed: changed}
	r, err := pw.ReachedBy(context.Background(), root, nil, "base", abs, playwright.Graph{CacheDir: t.TempDir()}, cov)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func skipped(r playwright.Reach) []string {
	var out []string
	for _, s := range r.Skipped {
		out = append(out, s.File)
	}
	return out
}

func unitTree(t *testing.T) string {
	t.Helper()
	root := coverageTree(t)
	plant(t, root, map[string]string{
		"src/unit/app.test.ts": "import { app } from '../app'\nexport const x = app\n",
		"src/unit/own.spec.ts": "export {}\n",
	})
	return root
}

func TestReachedByCoverageLeavesOutAUnitTestNoModuleImports(t *testing.T) {
	root := unitTree(t)
	r := reachedBy(t, root, recorded(), []string{"src/unit/app.test.ts"}, "src/unit/app.test.ts")
	if r.All || len(r.Listing.Tests) != 0 || !slices.Equal(skipped(r), []string{"src/unit/app.test.ts"}) || !strings.Contains(r.Skipped[0].Reason, "test") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageStillSelectsByTheApplicationFileChangedBesideAUnitTest(t *testing.T) {
	root := unitTree(t)
	r := reachedBy(t, root, recorded(), []string{"src/app.ts", "src/unit/app.test.ts"}, "src/app.ts", "src/unit/app.test.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "c.spec.ts"}) || !slices.Equal(skipped(r), []string{"src/unit/app.test.ts"}) {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAUnitTestAModuleImports(t *testing.T) {
	root := unitTree(t)
	plant(t, root, map[string]string{"src/helper.ts": "import './unit/app.test'\n"})
	r := reachedBy(t, root, recorded(), []string{"src/unit/app.test.ts"}, "src/unit/app.test.ts")
	if !r.All || len(r.Skipped) != 0 || !strings.Contains(r.Reason, "no recorded spec exercised src/unit/app.test.ts") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAUnitTestOnlyATestImportsThroughAHelper(t *testing.T) {
	root := unitTree(t)
	plant(t, root, map[string]string{
		"src/unit/shared.test.ts": "import './app.test'\n",
		"src/unit/loader.ts":      "import './shared.test'\n",
	})
	r := reachedBy(t, root, recorded(), []string{"src/unit/app.test.ts"}, "src/unit/app.test.ts")
	if !r.All || len(r.Skipped) != 0 {
		t.Fatalf("a non-test module reaches it through another test: %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAUnitTestASpecImports(t *testing.T) {
	root := unitTree(t)
	plant(t, root, map[string]string{"tests/a.spec.ts": "import '../src/unit/app.test'\n"})
	r := reachedBy(t, root, recorded(), []string{"src/unit/app.test.ts"}, "src/unit/app.test.ts")
	if !r.All || len(r.Skipped) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAUnitTestWhenTheApplicationLoadsModulesByAComputedName(t *testing.T) {
	root := unitTree(t)
	plant(t, root, map[string]string{"src/app.ts": "export const app = (name: string) => import(name)\n"})
	r := reachedBy(t, root, recorded(), []string{"src/unit/app.test.ts"}, "src/unit/app.test.ts")
	if !r.All || len(r.Skipped) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAUnitTestThatDoesNotExistAnyMore(t *testing.T) {
	root := unitTree(t)
	r := reachedBy(t, root, recorded(), []string{"src/unit/gone.test.ts"}, "src/unit/gone.test.ts")
	if !r.All || len(r.Skipped) != 0 || !strings.Contains(r.Reason, "is gone") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAUnitTestTheMapRecorded(t *testing.T) {
	root := unitTree(t)
	specs := recorded()
	specs["tests/b.spec.ts"] = append(specs["tests/b.spec.ts"], "src/unit/app.test.ts")
	r := reachedBy(t, root, specs, []string{"src/unit/app.test.ts"}, "src/unit/app.test.ts")
	if r.All || len(r.Skipped) != 0 || !slices.Equal(files(r), []string{"b.spec.ts"}) {
		t.Fatalf("a recorded file selects its specs, not a skip: %+v", r)
	}
}

func serverTree(t *testing.T) string {
	t.Helper()
	root := coverageTree(t)
	plant(t, root, map[string]string{
		"app/package.json":             `{"name":"web","dependencies":{"lib":"workspace:*"}}`,
		"app/src/main.ts":              "export {}\n",
		"app/other.html":               "<p>other</p>\n",
		"lib/package.json":             `{"name":"lib"}`,
		"lib/page.html":                "<p>lib</p>\n",
		"examples/demo/package.json":   `{"name":"demo"}`,
		"examples/demo/index.html":     "<p>demo</p>\n",
		"examples/demo/main.ts":        "export {}\n",
		"examples/demo/vite.config.ts": "export default {}\n",
		"examples/other/package.json":  `{"name":"other"}`,
		"examples/other/index.html":    "<p>other</p>\n",
		"stray.html":                   "<p>stray</p>\n",
	})
	return root
}

func appSpecs() map[string][]string {
	specs := recorded()
	specs["tests/a.spec.ts"] = append(specs["tests/a.spec.ts"], "app/src/main.ts")
	return specs
}

func devServer() map[string]any {
	return map[string]any{"command": "npm run dev", "cwd": "app"}
}

func TestReachedByCoverageLeavesOutAFileOfAPackageTheWebServerDoesNotUse(t *testing.T) {
	root := serverTree(t)
	r := reachedServing(t, root, devServer(), appSpecs(), "examples/demo/index.html", "examples/demo/main.ts")
	if r.All || len(r.Listing.Tests) != 0 || len(r.Skipped) != 2 || !strings.Contains(r.Skipped[0].Reason, "examples/demo") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAFileTheWebServerAppCanUse(t *testing.T) {
	root := serverTree(t)
	cases := map[string]string{
		"app/other.html": "the application's own package",
		"lib/page.html":  "a workspace dependency of the application",
		"stray.html":     "a file of no nested package",
	}
	for file, why := range cases {
		r := reachedServing(t, root, devServer(), appSpecs(), file)
		if !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s (%s): %+v", file, why, r)
		}
	}
}

func TestReachedByCoverageRunsEveryTestForABuildInputEvenInAnUnusedPackage(t *testing.T) {
	root := serverTree(t)
	for _, file := range []string{"examples/demo/package.json", "examples/demo/vite.config.ts"} {
		if r := reachedServing(t, root, devServer(), appSpecs(), file); !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s: %+v", file, r)
		}
	}
}

func TestReachedByCoverageRunsEveryTestWhenTheWebServerIsUnknown(t *testing.T) {
	root := serverTree(t)
	for name, server := range map[string]map[string]any{"none": nil, "no command": {"url": "http://localhost:3000"}} {
		if r := reachedServing(t, root, server, appSpecs(), "examples/demo/index.html"); !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

func TestReachedByCoverageRunsEveryTestWhenSomethingNamesThePackage(t *testing.T) {
	cases := map[string]func(t *testing.T, root string) map[string]any{
		"the command": func(*testing.T, string) map[string]any {
			return map[string]any{"command": "npm run dev --prefix examples/demo", "cwd": "app"}
		},
		"a manifest of the application": func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"app/package.json": `{"name":"web","scripts":{"dev":"vite examples/demo"}}`})
			return devServer()
		},
		"a dependency of the application": func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"lib/package.json": `{"name":"lib","dependencies":{"demo":"workspace:*"}}`})
			return devServer()
		},
		"a spec": func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"tests/c.spec.ts": "export const dir = 'examples/demo'\n"})
			return devServer()
		},
	}
	for name, setup := range cases {
		root := serverTree(t)
		server := setup(t, root)
		if r := reachedServing(t, root, server, appSpecs(), "examples/demo/index.html"); !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

func TestReachedByCoverageRunsEveryTestWhenTheWebServerRunsFromTheRoot(t *testing.T) {
	root := serverTree(t)
	server := map[string]any{"command": "npx serve ."}
	if r := reachedServing(t, root, server, appSpecs(), "examples/demo/index.html"); r.All || len(r.Skipped) != 1 {
		t.Fatalf("a server from the root still has packages it does not depend on: %+v", r)
	}
	plant(t, root, map[string]string{"package.json": `{"name":"e2e","devDependencies":{"demo":"workspace:*"}}`})
	if r := reachedServing(t, root, server, appSpecs(), "examples/demo/index.html"); !r.All || len(r.Skipped) != 0 {
		t.Fatalf("the root depends on it: %+v", r)
	}
}
