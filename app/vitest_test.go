package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func vitestRepo(t *testing.T, files map[string]string) (app.Env, string) {
	t.Helper()
	jestReady(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, files)
	git(t, dir, "init", "-q", "-b", "main")
	commitChange(t, dir, "init")
	return newEnv(t, dir), dir
}

const vitestPackage = `{"name":"p","private":true,"type":"module","devDependencies":{"vitest":"^3"}}` + "\n"

func vitestProject(t *testing.T) (app.Env, string) {
	t.Helper()
	env, dir := vitestRepo(t, map[string]string{
		"package.json":  vitestPackage,
		".gitignore":    "node_modules\n.shinsoku\n",
		"src/a.ts":      "export const a = () => 1\n",
		"src/b.ts":      "export const b = () => 2\n",
		"src/a.test.ts": "import { test, expect } from 'vitest'\nimport { a } from './a'\ntest('a', () => expect(a()).toBe(1))\n",
		"src/b.test.ts": "import { test, expect } from 'vitest'\nimport { b } from './b'\ntest('b', () => expect(b()).toBe(2))\n",
	})
	cmd := exec.CommandContext(t.Context(), "npm", "install", "--no-fund", "--no-audit", "--ignore-scripts")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("npm install: %v\n%s", err, out)
	}
	commitChange(t, dir, "lockfile")
	return env, dir
}

func TestVitestRunExecutesOnlyTheFilesTheChangeReachesAndAllRunsEverything(t *testing.T) {
	env, dir := vitestProject(t)
	edit := func(rel, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edit("src/a.ts", "export const a = () => 1 // edited\n")
	changed := cli(t, env, "vitest", "run")
	if changed.code != app.ExitOK || !strings.Contains(changed.stdout, "affected 1 test file: src/a.test.ts") || strings.Contains(changed.stdout, "b.test.ts") {
		t.Fatalf("an edit in a runs a.test.ts only: %d\n%s%s", changed.code, changed.stdout, changed.stderr)
	}
	all := cli(t, env, "vitest", "run", "--all")
	if all.code != app.ExitOK || !strings.Contains(all.stdout, "scope    all: --all") || !strings.Contains(all.stdout, "b.test.ts") {
		t.Fatalf("--all: %d\n%s%s", all.code, all.stdout, all.stderr)
	}
	edit("src/a.ts", "export const a = () => 1\n")
	none := cli(t, env, "vitest", "run")
	if none.code != app.ExitOK || !strings.Contains(none.stdout, "NOTHING AFFECTED") {
		t.Fatalf("an unchanged tree: %d\n%s%s", none.code, none.stdout, none.stderr)
	}
	edit("package.json", strings.Replace(vitestPackage, `"p"`, `"q"`, 1))
	manifest := cli(t, env, "vitest", "run")
	if manifest.code != app.ExitOK || !strings.Contains(manifest.stdout, "scope    all: package.json is a lockfile or package manifest") {
		t.Fatalf("a manifest change runs everything: %d\n%s%s", manifest.code, manifest.stdout, manifest.stderr)
	}
}

func TestVitestRunExitsNonZeroWhenASelectedTestFails(t *testing.T) {
	env, dir := vitestProject(t)
	if err := os.WriteFile(filepath.Join(dir, "src", "b.ts"), []byte("export const b = () => 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, env, "vitest", "run")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "affected 1 test file: src/b.test.ts") {
		t.Fatalf("a failing selected test fails the run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestVitestRunRunsEverythingAndSaysWhyWhenTheListingFails(t *testing.T) {
	for name, script := range map[string]string{
		"a listing that is not JSON": "fs.writeFileSync(process.argv.find((a) => a.startsWith('--json=')).slice(7), 'not json')\n",
		"a listing that exits 1":     "process.exit(1)\n",
	} {
		env, dir := vitestRepo(t, map[string]string{
			"node_modules/vitest/vitest.mjs": "import fs from 'node:fs'\nif (process.argv[2] === 'list') { " + script + " } else { console.log('RAN ' + process.argv.slice(3).join(' ')) }\n",
			"src/a.ts":                       "export const a = 1\n",
			".gitignore":                     ".shinsoku\n",
		})
		if err := os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("export const a = 2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r := cli(t, env, "vitest", "run")
		if r.code != app.ExitOK || !strings.Contains(r.stdout, "scope    all: vitest list failed") || !strings.Contains(r.stdout, "RAN") {
			t.Fatalf("%s: %d\n%s%s", name, r.code, r.stdout, r.stderr)
		}
	}
}

func TestVitestRunRunsEverythingOnAScheduleAndWithoutAGitBase(t *testing.T) {
	env, _ := vitestRepo(t, map[string]string{
		"node_modules/vitest/vitest.mjs": "console.log('RAN ' + process.argv.slice(2).join(' '))\n",
		".gitignore":                     ".shinsoku\n",
		"src/a.ts":                       "export const a = 1\n",
	})
	scheduled := env
	scheduled.Environ = append(scheduled.Environ, "GITHUB_EVENT_NAME=schedule")
	if r := cli(t, scheduled, "vitest", "run"); r.code != app.ExitOK || !strings.Contains(r.stdout, "scope    all: a scheduled run") {
		t.Fatalf("scheduled: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	plain := newEnv(t, t.TempDir())
	if r := cli(t, plain, "vitest", "run"); !strings.Contains(r.stdout, "scope    all: no base revision") {
		t.Fatalf("no repository: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestVitestRunNamesFilesRelativeToTheRealProjectFolderWhenItIsReachedThroughASymlink(t *testing.T) {
	_, dir := vitestRepo(t, map[string]string{
		"node_modules/vitest/vitest.mjs": "import fs from 'node:fs'\nif (process.argv[2] === 'list') { fs.writeFileSync(process.argv.find((a) => a.startsWith('--json=')).slice(7), JSON.stringify([{ file: process.cwd() + '/src/a.test.ts' }])) } else { console.log('RAN ' + process.argv.slice(3).join(' ')) }\n",
		"src/a.ts":                       "export const a = 1\n",
		"src/a.test.ts":                  "export {}\n",
		".gitignore":                     ".shinsoku\n",
	})
	if err := os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("export const a = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks need a privilege on Windows: %v", err)
		}
		t.Fatal(err)
	}
	r := cli(t, newEnv(t, link), "vitest", "run")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "affected 1 test file: src/a.test.ts") || !strings.Contains(r.stdout, "RAN src/a.test.ts") {
		t.Fatalf("through a symlink: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestVitestRunRefusesAllTogetherWithABase(t *testing.T) {
	r := cli(t, newEnv(t, t.TempDir()), "vitest", "run", "--all", "--base", "HEAD")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, "--all") || !strings.Contains(r.stderr, "--base") {
		t.Fatalf("--all with --base: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}
