package playwright_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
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

func TestReachedByCoverageLeavesOutAUnitTestThatDoesNotExistAnyMoreAndNoModuleNames(t *testing.T) {
	root := unitTree(t)
	r := reachedBy(t, root, recorded(), []string{"src/unit/gone.test.ts"}, "src/unit/gone.test.ts")
	if r.All || len(r.Listing.Tests) != 0 || !slices.Equal(skipped(r), []string{"src/unit/gone.test.ts"}) {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAUnitTestThatDoesNotExistAnyMoreAndAModuleNames(t *testing.T) {
	root := unitTree(t)
	plant(t, root, map[string]string{"src/helper.ts": "import './unit/gone.test'\n"})
	r := reachedBy(t, root, recorded(), []string{"src/unit/gone.test.ts"}, "src/unit/gone.test.ts")
	if !r.All || len(r.Skipped) != 0 || !strings.Contains(r.Reason, "a deleted test file that a module names") {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageLeavesOutATestOfAnotherRunnerInsideTheTestDirectory(t *testing.T) {
	root := unitTree(t)
	plant(t, root, map[string]string{"tests/unit/only.test.ts": "export {}\n"})
	r := reachedBy(t, root, recorded(), []string{"tests/unit/only.test.ts"}, "tests/unit/only.test.ts")
	if r.All || len(r.Listing.Tests) != 0 || !slices.Equal(skipped(r), []string{"tests/unit/only.test.ts"}) {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageNeverLeavesOutATestNamedFileTheBrowserLoadedWithoutAnImport(t *testing.T) {
	root := unitTree(t)
	plant(t, root, map[string]string{"tests/fixtures/page.test.ts": "export {}\n"})
	specs := recorded()
	specs["tests/b.spec.ts"] = append(specs["tests/b.spec.ts"], "tests/fixtures/page.test.ts")
	r := reachedBy(t, root, specs, []string{"tests/fixtures/page.test.ts"}, "tests/fixtures/page.test.ts")
	if len(r.Skipped) != 0 || (!r.All && !slices.Contains(files(r), "b.spec.ts")) {
		t.Fatalf("a file a spec loaded must select its specs or run every test: %+v", r)
	}
}

func TestReachedByCoverageStillSelectsByAHelperImportedByASpecInsideTheTestDirectory(t *testing.T) {
	root := unitTree(t)
	plant(t, root, map[string]string{"tests/helpers/shared.test.ts": "export const shared = 1\n", "tests/a.spec.ts": "import { shared } from './helpers/shared.test'\n"})
	r := reachedBy(t, root, recorded(), []string{"tests/helpers/shared.test.ts"}, "tests/helpers/shared.test.ts")
	if r.All || len(r.Skipped) != 0 || !slices.Equal(files(r), []string{"a.spec.ts"}) {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageLeavesOutAUnitTestOnlyAWholeDirectoryOfARunCovers(t *testing.T) {
	root := unitTree(t)
	specs := recorded()
	specs["tests/b.spec.ts"] = append(specs["tests/b.spec.ts"], "src/unit/")
	r := reachedBy(t, root, specs, []string{"src/unit/app.test.ts"}, "src/unit/app.test.ts")
	if r.All || len(r.Listing.Tests) != 0 || !slices.Equal(skipped(r), []string{"src/unit/app.test.ts"}) {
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

func TestReachedByCoverageRunsEveryTestForABuildInputOfAPackageTheWorkspaceHolds(t *testing.T) {
	cases := map[string]string{
		"a pnpm workspace":   "packages:\n  - 'examples/*'\n  - '!examples/other'\n",
		"a recursive glob":   "packages:\n  - \"examples/**\"\n",
		"a broken workspace": "packages:\n  - '{examples,libs}/*'\n",
	}
	for name, yaml := range cases {
		root := serverTree(t)
		plant(t, root, map[string]string{"pnpm-workspace.yaml": yaml})
		for _, file := range []string{"examples/demo/package.json", "examples/demo/vite.config.ts"} {
			if r := reachedServing(t, root, devServer(), appSpecs(), file); !r.All || len(r.Skipped) != 0 {
				t.Fatalf("%s %s: %+v", name, file, r)
			}
		}
	}
	root := serverTree(t)
	plant(t, root, map[string]string{"package.json": `{"name":"e2e","workspaces":["examples/*"]}`})
	if r := reachedServing(t, root, devServer(), appSpecs(), "examples/demo/package.json"); !r.All || len(r.Skipped) != 0 {
		t.Fatalf("a package.json workspace: %+v", r)
	}
}

func TestReachedByCoverageLeavesOutABuildInputOfAnUnusedPackageOutsideTheWorkspace(t *testing.T) {
	root := serverTree(t)
	plant(t, root, map[string]string{"pnpm-workspace.yaml": "packages:\n  - 'app'\n  - '!examples/**/*'\n"})
	r := reachedServing(t, root, devServer(), appSpecs(), "examples/demo/package.json", "examples/demo/vite.config.ts")
	if r.All || len(r.Listing.Tests) != 0 || len(r.Skipped) != 2 {
		t.Fatalf("got %+v", r)
	}
	if r := reachedServing(t, root, devServer(), appSpecs(), "examples/gone/package.json"); r.All || len(r.Skipped) != 1 {
		t.Fatalf("a deleted manifest of an unused package outside the workspace: %+v", r)
	}
	for _, file := range []string{"package.json", "app/package.json", "playwright.config.ts", "pnpm-lock.yaml"} {
		if r := reachedServing(t, root, devServer(), appSpecs(), file); !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s: %+v", file, r)
		}
	}
}

func TestReachedByCoverageLeavesOutATypeDeclarationNothingNames(t *testing.T) {
	root := serverTree(t)
	plant(t, root, map[string]string{"app/flow/Lib.js.flow": "// @flow\n", "app/types/api.d.ts": "export {}\n"})
	r := reachedServing(t, root, devServer(), appSpecs(), "app/flow/Lib.js.flow", "app/types/api.d.ts")
	if r.All || len(r.Listing.Tests) != 0 || len(r.Skipped) != 2 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForATypeDeclarationSomethingNames(t *testing.T) {
	root := serverTree(t)
	plant(t, root, map[string]string{"app/flow/Lib.js.flow": "// @flow\n", "app/src/main.ts": "export const f = 'Lib.js.flow'\n"})
	if r := reachedServing(t, root, devServer(), appSpecs(), "app/flow/Lib.js.flow"); !r.All || len(r.Skipped) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageSaysWhyAFileWasNotLeftOut(t *testing.T) {
	root := serverTree(t)
	r := reachedServing(t, root, devServer(), appSpecs(), "lib/page.html")
	if !r.All || !strings.Contains(r.Reason, "no recorded spec exercised lib/page.html") || !strings.Contains(r.Reason, "not left out: lib/page.html: package lib is a workspace dependency of") {
		t.Fatalf("got %q", r.Reason)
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

func scriptTree(t *testing.T, root, rootScripts, appScripts string) {
	t.Helper()
	plant(t, root, map[string]string{
		"package.json":     `{"name":"e2e","scripts":` + rootScripts + `}`,
		"app/package.json": `{"name":"web","scripts":` + appScripts + `,"dependencies":{"lib":"workspace:*"}}`,
	})
}

func TestReachedByCoverageLeavesOutAPackageOnlyAScriptTheWebServerDoesNotRunNames(t *testing.T) {
	root := serverTree(t)
	scriptTree(t, root, `{"build-docs":"npm --prefix examples/demo run build","start:demo":"vite examples/demo"}`, `{"dev":"vite"}`)
	r := reachedServing(t, root, devServer(), appSpecs(), "examples/demo/index.html", "examples/demo/main.ts")
	if r.All || len(r.Listing.Tests) != 0 || len(r.Skipped) != 2 {
		t.Fatalf("a script nothing runs must not keep a package in play: %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestWhenAScriptTheWebServerReachesNamesThePackage(t *testing.T) {
	cases := map[string]struct{ root, app string }{
		"directly":                  {`{"build-docs":"vite examples/demo"}`, `{"dev":"npm --prefix .. run build-docs"}`},
		"through two calls":         {`{"start":"npm run docs","docs":"npm --prefix examples/demo run build"}`, `{"dev":"npm --prefix .. run start"}`},
		"through a hook":            {`{"prestart":"vite examples/demo","start":"vite"}`, `{"dev":"npm --prefix .. run start"}`},
		"after a directory change":  {`{"start":"cd examples/demo && vite"}`, `{"dev":"npm --prefix .. run start"}`},
		"through a script chain":    {`{"docs":"vite examples/demo"}`, `{"dev":"vite && npm --prefix .. run docs"}`},
		"through a runner not read": {`{"docs":"vite examples/demo"}`, `{"dev":"run-p vite docs"}`},
		"through a shell":           {`{"docs":"vite examples/demo"}`, `{"dev":"sh -c 'npm --prefix .. run docs'"}`},
		"through an implicit call":  {`{"start":"vite examples/demo"}`, `{"dev":"npm --prefix .. start"}`},
	}
	for name, c := range cases {
		root := serverTree(t)
		scriptTree(t, root, c.root, c.app)
		if r := reachedServing(t, root, devServer(), appSpecs(), "examples/demo/index.html"); !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

func TestReachedByCoverageRunsEveryTestWhenAScriptItCannotFollowNamesThePackage(t *testing.T) {
	cases := map[string]string{
		"a runner of several scripts": `{"dev":"run-p vite other"}`,
		"a workspace filter":          `{"dev":"pnpm --filter web run other"}`,
		"a subshell":                  `{"dev":"(cd .. && vite)"}`,
		"a command substitution":      `{"dev":"vite $(echo x)"}`,
		"a script that is missing":    `{"dev":"npm run missing"}`,
	}
	for name, app := range cases {
		root := serverTree(t)
		scriptTree(t, root, `{"other":"vite examples/demo"}`, app)
		if r := reachedServing(t, root, devServer(), appSpecs(), "examples/demo/index.html"); !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

func TestReachedByCoverageLeavesOutADocumentNothingTheWebServerRunsNames(t *testing.T) {
	root := serverTree(t)
	scriptTree(t, root, `{"release":"node scripts/release.mjs"}`, `{"dev":"vite"}`)
	plant(t, root, map[string]string{
		".changeset/note.md":     "release note\n",
		"scripts/release.mjs":    "import fs from 'node:fs'\nfs.readdirSync('.changeset')\n",
		"notes/plan.txt":         "plan\n",
		"stray/CONTRIBUTING.mdx": "how\n",
	})
	r := reachedServing(t, root, devServer(), appSpecs(), ".changeset/note.md", "notes/plan.txt", "stray/CONTRIBUTING.mdx")
	if r.All || len(r.Listing.Tests) != 0 || len(r.Skipped) != 3 || !strings.Contains(r.Skipped[0].Reason, "documentation") {
		t.Fatalf("a release script is not part of an end-to-end run: %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForADocumentSomethingTheEndToEndRunNames(t *testing.T) {
	cases := map[string]func(t *testing.T, root string) map[string]any{
		"a script the server runs": func(t *testing.T, root string) map[string]any {
			t.Helper()
			scriptTree(t, root, `{"serve":"node serve.mjs .changeset/note.md"}`, `{"dev":"npm --prefix .. run serve"}`)
			return devServer()
		},
		"the command": func(*testing.T, string) map[string]any {
			return map[string]any{"command": "node serve.mjs .changeset/note.md", "cwd": "app"}
		},
		"a spec": func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"tests/c.spec.ts": "export const note = '.changeset/note.md'\n"})
			return devServer()
		},
		"a module the browser loaded": func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"app/src/main.ts": "export const note = import('../../.changeset/note.md?raw')\n"})
			return devServer()
		},
		"a module that globs markdown": func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"app/src/main.ts": "export const all = import.meta.glob('../../**/*.md')\n"})
			return devServer()
		},
		"a module that lists its directory": func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"app/src/main.ts": "export const all = readdir('.changeset')\n"})
			return devServer()
		},
	}
	for name, setup := range cases {
		root := serverTree(t)
		plant(t, root, map[string]string{".changeset/note.md": "release note\n"})
		server := setup(t, root)
		if r := reachedServing(t, root, server, appSpecs(), ".changeset/note.md"); !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

func TestReachedByCoverageRunsEveryTestForADocumentInsideTheTestDirectories(t *testing.T) {
	root := serverTree(t)
	plant(t, root, map[string]string{"tests/fixtures/notes.md": "notes\n"})
	if r := reachedServing(t, root, devServer(), appSpecs(), "tests/fixtures/notes.md"); !r.All || len(r.Skipped) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForADocumentWhenTheWebServerIsUnknown(t *testing.T) {
	root := serverTree(t)
	plant(t, root, map[string]string{".changeset/note.md": "release note\n"})
	if r := reachedServing(t, root, nil, appSpecs(), ".changeset/note.md"); !r.All || len(r.Skipped) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestReachedByCoverageClassifiesAFileThatIsGoneByItsPath(t *testing.T) {
	root := serverTree(t)
	r := reachedServing(t, root, devServer(), appSpecs(), "examples/gone/index.html", "examples/gone/src/main.ts")
	if r.All || len(r.Listing.Tests) != 0 || len(r.Skipped) != 2 || !strings.Contains(r.Skipped[0].Reason, "gone") {
		t.Fatalf("a file of a directory that is gone and that nothing names is left out: %+v", r)
	}
}

func TestReachedByCoverageRunsEveryTestForAFileThatIsGoneWhenItCouldMatter(t *testing.T) {
	cases := map[string]struct {
		file  string
		setup func(t *testing.T, root string) map[string]any
	}{
		"the application's own package":   {"app/old/page.html", func(*testing.T, string) map[string]any { return devServer() }},
		"a directory that is still there": {"docs/old.html", func(*testing.T, string) map[string]any { return devServer() }},
		"a file at the top of the tree":   {"gone.html", func(*testing.T, string) map[string]any { return devServer() }},
		"a spec that names its directory": {"examples/gone/index.html", func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"tests/c.spec.ts": "export const d = 'examples/gone'\n"})
			return devServer()
		}},
		"the command": {"examples/gone/index.html", func(*testing.T, string) map[string]any {
			return map[string]any{"command": "npm run dev --prefix examples/gone", "cwd": "app"}
		}},
		"a script the server runs that names its collection": {"examples/gone/index.html", func(t *testing.T, root string) map[string]any {
			t.Helper()
			scriptTree(t, root, `{"all":"vite examples/*"}`, `{"dev":"npm --prefix .. run all"}`)
			return devServer()
		}},
		"a build input of the workspace": {"examples/gone/package.json", func(t *testing.T, root string) map[string]any {
			t.Helper()
			plant(t, root, map[string]string{"pnpm-workspace.yaml": "packages:\n  - 'examples/*'\n"})
			return devServer()
		}},
		"an unknown server": {"examples/gone/index.html", func(*testing.T, string) map[string]any { return nil }},
	}
	for name, c := range cases {
		root := serverTree(t)
		server := c.setup(t, root)
		if r := reachedServing(t, root, server, appSpecs(), c.file); !r.All || len(r.Skipped) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}
