package jest_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/resultcache"
	"github.com/versatile-sh/vtc/internal/split/jest"
)

func hiddenProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"package.json": "{}\n", "package-lock.json": "{}\n", "src/x.js": "1\n",
		"__mocks__/left-pad.js": "1\n", "src/__mocks__/x.js": "1\n", "src/__mocks__/data.json": "{}\n",
		"packages/ui/index.js": "1\n", "patches/a.patch": "a\n", ".env": "A=1\n", "node_modules/.package-lock.json": "{}\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "packages", "ui"), filepath.Join(root, "node_modules", "ui")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on windows")
		}
		t.Fatal(err)
	}
	return root
}

func hiddenFacts(t *testing.T, root string) resultcache.Facts {
	t.Helper()
	l := listingFor(t, map[string]any{"id": "x", "rootDir": root, "roots": []string{root}})
	p, err := jest.SoleProject(l)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Graph(root, "", time.Now); err != nil {
		t.Fatal(err)
	}
	f, err := jest.Facts(root, l, p, func(string) ([]string, bool) { return nil, true }, []string{"--ci"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFactsChangeWithAMockNoImportEdgeReaches(t *testing.T) {
	root := hiddenProject(t)
	last := hiddenFacts(t, root).Config
	for _, name := range []string{"__mocks__/left-pad.js", "src/__mocks__/x.js", "src/__mocks__/data.json", "src/__mocks__/new.js"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte("changed "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got := hiddenFacts(t, root).Config
		if got == last {
			t.Fatalf("editing %s left the config digest unchanged", name)
		}
		last = got
	}
}

func TestFactsChangeWithWhatTheInstallHoldsBeyondTheLockfile(t *testing.T) {
	root := hiddenProject(t)
	last := hiddenFacts(t, root).Lockfile
	for name, body := range map[string]string{
		"node_modules/.package-lock.json": "{\"a\":1}\n",
		"patches/a.patch":                 "b\n",
		".env":                            "A=2\n",
		"packages/ui/index.js":            "2\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		got := hiddenFacts(t, root).Lockfile
		if got == last {
			t.Fatalf("editing %s left the lockfile digest unchanged", name)
		}
		last = got
	}
}

func TestFileReaderFlagsEveryWayATestCanReadDataItsImportsDoNotName(t *testing.T) {
	root := t.TempDir()
	cases := map[string]string{
		"actual.js":  "const fs = jest.requireActual('fs')\n",
		"mock.js":    "const fs = jest.requireMock(\"fs\")\n",
		"effect.ts":  "import 'dotenv/config'\n",
		"dotenv.js":  "require('dotenv').config()\n",
		"spawn.js":   "const { execSync } = require('node:child_process')\n",
		"dynamic.ts": "const fs = await import( 'fs' )\n",
		"builtin.js": "process.getBuiltinModule('fs')\n",
		"tick.js":    "require(`fs`)\n",
		"thread.js":  "const { Worker } = require('worker_threads')\n",
		"create.js":  "import { createRequire } from 'node:module'\n",
		"env.js":     "/** @jest-environment ./tools/env.js */\n",
		"node.js":    "/**\n * @jest-environment node\n */\n",
		"plain.js":   "const a = require('./a')\n",
	}
	want := map[string]bool{"plain.js": false, "node.js": false}
	r := &jest.FileReader{Root: root}
	for name, body := range cases {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		_, plain := want[name]
		if got := r.Reads(name); got == plain {
			t.Errorf("Reads(%s) = %v", name, got)
		}
	}
}

func TestFileReaderFlagsWhatDependsOnMoreThanFiles(t *testing.T) {
	root := t.TempDir()
	r := &jest.FileReader{Root: root}
	n := 0
	for body, want := range map[string]bool{
		"require('http').get(url)": true, "import net from 'node:net'": true, "await fetch(url)": true, "new WebSocket(url)": true,
		"Date.now()": true, "new Date()": true, "new Date": true, "new Date;": true, "const D = Date": true, "performance.now()": true,
		"Math.random()": true, "const { random } = Math": true, "crypto.randomUUID()": true, "process.exitCode = 1": true, "process.chdir('/')": true,
		"process.env['GITHUB_' + x]": true, "Object.keys(process.env)": true, "{ ...process.env }": true, "const { env } = process": true, "const { A } = process.env": true, "process['env'].A": true,
		"process.env[name]": true, "process.env?.PWD": true, "process.env['SHLVL']": true, "process.env['MODE']": false, "process.env?.MODE": false, "test('process a row', f)": false, "import p from 'node:process'": true,
		"process.env.GITHUB_SHA": true, "process.env.HOSTNAME": true, "require('fs')": true,
		"new Date(0)": false, "x instanceof Date": false, "Math.max(1, 2)": false, "process.env.MODE": false, "require('./http')": false, "prefetch(url)": false,
	} {
		n++
		name := fmt.Sprintf("f%d.js", n)
		if err := os.WriteFile(filepath.Join(root, name), []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := r.Open(name); got != want {
			t.Errorf("Open(%s) = %v, want %v", body, got, want)
		}
	}
}

func TestFactsRefuseARunWhoseResultItsTestFilesDoNotExplain(t *testing.T) {
	root := hiddenProject(t)
	for name, body := range map[string]string{"up.js": "module.exports = () => {}\n", "reads.js": "require('fs')\n", "env.js": "require('./word')\n", "word.js": "1\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	imports := func(f string) ([]string, bool) {
		if f == "env.js" {
			return []string{"word.js"}, true
		}
		return nil, true
	}
	facts := func(key string, value any, global string, whole bool) (resultcache.Facts, error) {
		t.Helper()
		l := listingFor(t, map[string]any{"rootDir": root, "roots": []string{root}, key: value})
		l.Global, l.Whole = json.RawMessage(global), whole
		p, err := jest.SoleProject(l)
		if err != nil {
			t.Fatal(err)
		}
		return jest.Facts(root, l, p, imports, nil, nil)
	}
	const plain = `{"updateSnapshot":"none","reporters":[["default",{}],["github-actions",{}]],"collectCoverage":false}`
	for _, global := range []string{
		`null`, `{}`, `{"updateSnapshot":"new"}`, `{"updateSnapshot":"none","collectCoverage":true}`, `{"updateSnapshot":"none","reporters":[["/r/rep.js",{}]]}`,
		`{"updateSnapshot":"none","testResultsProcessor":"/r/p.js"}`, `{"updateSnapshot":"none","globalTeardown":"/r/down.js"}`,
		`{"updateSnapshot":"none","detectOpenHandles":true}`, `{"updateSnapshot":"none","randomize":true}`,
	} {
		if _, err := facts("id", "x", global, false); !errors.Is(err, resultcache.ErrUncacheable) {
			t.Errorf("%s: %v", global, err)
		}
	}
	for key, value := range map[string]any{
		"globalSetup": filepath.Join(root, "up.js"), "globalTeardown": filepath.Join(root, "up.js"), "runner": "/r/own-runner.js", "testEnvironment": filepath.Join(root, "reads.js"),
		"setupFiles": []string{filepath.Join(root, "reads.js")},
	} {
		if _, err := facts(key, value, plain, false); !errors.Is(err, resultcache.ErrUncacheable) {
			t.Errorf("%s: %v", key, err)
		}
	}
	if _, err := facts("id", "x", `{"updateSnapshot":"none","reporters":[["jest-junit",{}]]}`, true); err != nil {
		t.Errorf("a reporter of a run of every file: %v", err)
	}
	was, err := facts("testEnvironment", filepath.Join(root, "env.js"), plain, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "word.js"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if now, err := facts("testEnvironment", filepath.Join(root, "env.js"), plain, false); err != nil || now.Config == was.Config {
		t.Errorf("a module the test environment imports changed, and the facts did not: %v", err)
	}
}

func TestConfigReadsSeesEveryReadButTheOneOfSwcrc(t *testing.T) {
	root := t.TempDir()
	r := &jest.FileReader{Root: root}
	for body, want := range map[string]bool{
		"const fs = require('fs')\nconst c = JSON.parse(fs.readFileSync(`${__dirname}/.swcrc`, 'utf8'))\n": false,
		"const fs = require('fs')\nconst c = fs.readFileSync('src/x.js', 'utf8')\n":                        true,
		"require('child_process').execSync('make')\n":                                                      true,
		"module.exports = { transform: {} }\n":                                                             false,
	} {
		if err := os.WriteFile(filepath.Join(root, "jest.config.js"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := r.ConfigReads("jest.config.js"); got != want {
			t.Errorf("ConfigReads = %v, want %v for\n%s", got, want, body)
		}
	}
}

func TestModulesHoldWhatTheBabelConfigAndTheTransformNameByPath(t *testing.T) {
	root := t.TempDir()
	writeIn(t, root, map[string]string{
		"babel.config.js": "module.exports = { plugins: ['./tools/plug', ['module-resolver', { alias: { '@': './src' } }]], extends: './base.json' }\n", "tools/plug.js": "1\n", "src/a.js": "1\n",
		"base.json": `{"plugins": ["./tools/deep.cjs"]}`, "tools/deep.cjs": "1\n", "lib/.babelrc.json": `{"plugins": ["../tools/sub"]}`, "tools/sub/index.js": "1\n",
		"tsconfig.test.json": "{}", "package.json": `{"files": ["./src/a.js"]}`, "node_modules/x/.babelrc": `{"plugins": ["./no.js"]}`, "node_modules/x/no.js": "1\n",
	})
	p, err := jest.SoleProject(listingFor(t, map[string]any{"rootDir": root, "roots": []string{root}, "transform": [][]any{{".ts$", "/m/node_modules/ts-jest/i.js", map[string]any{"tsconfig": "<rootDir>/tsconfig.test.json"}}}}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Modules(root)
	if want := []string{"babel.config.js", "base.json", "tools/deep.cjs", "tools/plug.js", "tools/sub/index.js", "tsconfig.test.json"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("%q, %v, want %q", got, err, want)
	}
}

func TestAConfigAboveTheProjectIsFollowedAndAnyOtherFileThereRefused(t *testing.T) {
	top := t.TempDir()
	root := filepath.Join(top, "packages", "a")
	transform := func(options map[string]any) jest.Project {
		return jest.Project{Transform: []byte(`[[".ts$","/m/node_modules/ts-jest/i.js",` + string(must(t, options)) + `]]`)}
	}
	writeIn(t, top, map[string]string{"tsconfig.base.json": "{}", "tools/ast.js": "1", "packages/a/tsconfig.spec.json": `{"extends": "../../tsconfig.base.json"}`})
	if got, err := transform(map[string]any{"tsconfig": "<rootDir>/tsconfig.spec.json"}).Modules(root); err != nil || !slices.Equal(got, []string{"tsconfig.spec.json"}) {
		t.Errorf("a base config above the project: %q, %v", got, err)
	}
	if _, err := transform(map[string]any{"astTransformers": []string{"../../tools/ast.js"}}).Modules(root); err == nil {
		t.Error("a transformer above the project was accepted")
	}
}

func must(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestATypeEveryFileSeesCountsOnlyWhereTypesAreChecked(t *testing.T) {
	root := hiddenProject(t)
	writeIn(t, root, map[string]string{"types/g.d.ts": "declare const UNIT: number\n", "src/m.ts": "export const a = 1\n", "src/aug.ts": "export {}\ndeclare global { const B: number }\n"})
	project := func(transform string) (jest.Project, string) {
		t.Helper()
		l := listingFor(t, map[string]any{"rootDir": root, "roots": []string{root}, "transform": [][]string{{".ts$", transform}}})
		p, err := jest.SoleProject(l)
		if err != nil {
			t.Fatal(err)
		}
		f, err := jest.Facts(root, l, p, func(string) ([]string, bool) { return nil, true }, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p, f.Config
	}
	for transform, checked := range map[string]bool{"/m/node_modules/ts-jest/i.js": true, "/m/node_modules/@swc/jest/i.js": false} {
		p, was := project(transform)
		for file, global := range map[string]bool{"types/g.d.ts": true, "src/m.ts": false, "src/aug.ts": true} {
			if got := p.Ambient(root, []string{file}) != ""; got != (global && checked) {
				t.Errorf("%s: Ambient(%s) = %v", transform, file, got)
			}
			raw, err := os.ReadFile(filepath.Join(root, file))
			if err != nil {
				t.Fatal(err)
			}
			writeIn(t, root, map[string]string{file: string(raw) + "// edited\n"})
			if _, now := project(transform); (now != was) != (global && checked) {
				t.Errorf("%s: editing %s changed the facts: %v", transform, file, now != was)
			}
			_, was = project(transform)
		}
	}
}
