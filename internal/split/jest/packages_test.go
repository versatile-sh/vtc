package jest_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/jest"
)

func writeIn(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReaderNamesThePackageThatMayReadFilesAlsoBehindAnother(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	pkg := func(at, name, needs, code string) {
		writeIn(t, root, map[string]string{at + "/package.json": `{"name":"` + name + `","dependencies":{` + needs + `}}`, at + "/index.js": code})
	}
	pkg("node_modules/plain", "plain", `"loop":"1"`, "module.exports = 'fsx'")
	pkg("node_modules/loop", "loop", `"plain":"1"`, "module.exports = require('plain')")
	pkg("node_modules/reads", "reads", "", "const f = require(`node:fs`)")
	pkg("node_modules/behind", "behind", `"loop":"1","reads":"1"`, "module.exports = require('reads')")
	pkg("node_modules/nested", "nested", `"plain":"2"`, "1")
	pkg("node_modules/nested/node_modules/plain", "plain", "", "require('child_process')")
	pkg("node_modules/@s/types", "@s/types", "", "1")
	pkg("node_modules/proxyquire", "proxyquire", "", "1")
	pkg("node_modules/quiet", "quiet", "", "/* process.binding */ freeProcess.binding('util'); process.binding('util'); preinit(\"module\", vm)")
	pkg("node_modules/bound", "bound", "", "process.binding('fs').open")
	pkg("node_modules/loads", "loads", "", "const { createRequire } = require('module')")
	pkg("node_modules/jest", "jest", "", "require('fs')")
	pkg("lib/node_modules/plain", "plain", "", "import('fs/promises')")
	writeIn(t, root, map[string]string{"node_modules/@s/types/index.d.ts": "import 'fs'", "node_modules/native/package.json": "{}", "node_modules/native/build/a.node": ""})
	for range 2 {
		p := jest.OpenPackages(root, cache)
		for _, c := range []struct{ from, name, want string }{
			{"", "behind", "reads"}, {"", "plain", ""}, {"", "loop", ""}, {"", "reads", "reads"}, {"", "nested", "plain"}, {"lib", "plain", "plain"}, {"lib", "loop", ""},
			{"", "@s/types", ""}, {"", "proxyquire", "proxyquire"}, {"", "jest", ""}, {"", "quiet", ""}, {"", "bound", "bound"}, {"", "loads", "loads"}, {"", "native", "native"}, {"", "absent", "absent"},
		} {
			if got := p.Reader(filepath.Join(root, c.from), c.name); got != c.want {
				t.Errorf("Reader(%q, %s) = %q, want %q", c.from, c.name, got, c.want)
			}
		}
		if err := p.Save(); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := filepath.Glob(filepath.Join(cache, "jspackages", "*"))
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept %v, %v", kept, err)
	}
	if info, err := os.Stat(kept[0]); err != nil || info.Size() == 0 {
		t.Fatalf("%v %v", info, err)
	}
}

func TestOpenerAndToolNameThePackageThatDependsOnMore(t *testing.T) {
	root := t.TempDir()
	for name, code := range map[string]string{
		"clock": "module.exports = () => Date.now()", "ask": "require('https').get(u)", "still": "module.exports = 1", "babel-plugin-reads": "require('fs')",
		"@babel/preset-env": "require('fs')", "tr": "require('fs')", "@s/babel-preset-x": "require('fs')",
	} {
		writeIn(t, root, map[string]string{"node_modules/" + name + "/package.json": `{"peerDependencies":{"@babel/preset-env":"*"}}`, "node_modules/" + name + "/index.js": code})
	}
	p := jest.OpenPackages(root, "")
	for name, want := range map[string]string{"clock": "clock", "ask": "ask", "still": "@babel/preset-env"} {
		if got := p.Opener(root, name); got != want {
			t.Errorf("Opener(%s) = %q, want %q", name, got, want)
		}
	}
	if got := p.Reader(root, "clock"); got != "@babel/preset-env" {
		t.Errorf("Reader(clock) = %q", got)
	}
	for config, want := range map[string]string{
		"module.exports = { presets: ['@babel/preset-env'], plugins: ['still'] }": "", "module.exports = { plugins: [['reads', {}]] }": "babel-plugin-reads",
		"module.exports = { presets: ['@s/x'] }": "@s/babel-preset-x", "module.exports = { plugins: ['./own.js', 'tr'] }": "",
		"module.exports = { plugins: [require('tr')] }": "tr", "module.exports = { plugins: ['module:tr'] }": "tr",
	} {
		writeIn(t, root, map[string]string{"babel.config.js": config})
		if got := jest.OpenPackages(root, "").Tool(root, jest.Project{}, []string{"babel.config.js", "package.json"}); got != want {
			t.Errorf("%s: %q, want %q", config, got, want)
		}
	}
	transform := jest.Project{Transform: []byte(`[["\\.js$","` + filepath.ToSlash(root) + `/node_modules/tr/index.js",{}]]`)}
	inline := jest.Project{Transform: []byte(`[["\\.js$","/r/node_modules/babel-jest/build/index.js",{"parser":{"syntax":"tr"},"plugins":[["reads",{}]]}]]`)}
	if got := p.Tool(root, inline, nil); got != "babel-plugin-reads" {
		t.Errorf("a plugin in the options of the transform: %q", got)
	}
	if got := p.Tool(root, transform, nil); got != "tr" {
		t.Errorf("a transformer that reads: %q", got)
	}
}

func TestPackageOfReadsTheNamesOfTheImportGraph(t *testing.T) {
	for outside, want := range map[string]string{
		"pkg:a": "a", "pkg:@s/a": "@s/a", "node:fs": "", "types:node": "", "file:/r/node_modules/a/i.js": "a", "file:/r/node_modules/.pnpm/a@1/node_modules/@s/b/i.js": "@s/b",
	} {
		if got := jest.PackageOf(outside); got != want {
			t.Errorf("PackageOf(%s) = %q, want %q", outside, got, want)
		}
	}
}

func TestSetupPackagesAreAllThatTheConfigRuns(t *testing.T) {
	root := t.TempDir()
	at := func(name string) string {
		return filepath.Join(root, "node_modules", filepath.FromSlash(name), "index.js")
	}
	for _, name := range []string{"ser", "@s/setup", "env", "tr", "prettier", "mapped"} {
		writeIn(t, root, map[string]string{"node_modules/" + name + "/index.js": "1"})
	}
	p, err := jest.SoleProject(listingFor(t, map[string]any{
		"rootDir": root, "snapshotSerializers": []string{at("ser")}, "setupFilesAfterEnv": []string{at("@s/setup"), filepath.Join(root, "own.js")}, "testEnvironment": at("env"),
		"transform": [][]any{{".js$", at("tr"), map[string]any{}}}, "prettierPath": at("prettier"), "moduleNameMapper": [][]string{{"^m$", at("mapped")}},
		"transformIgnorePatterns": []string{"/node_modules/kept/"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := p.SetupPackages(), []string{"@s/setup", "env", "ser"}; !slices.Equal(got, want) {
		t.Fatalf("%q, want %q", got, want)
	}
}
