package jest_test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/resultcache"
	"github.com/versatile-sh/vtc/internal/split/jest"
)

func TestFactArgsDropsSelectionAndOutputFlagsAndKeepsRunShapingOnes(t *testing.T) {
	got := jest.FactArgs([]string{
		"--json", "--outputFile=r.json", "--shard", "1/2", "--testSequencer=/tmp/s.js", "--reporters", "default",
		"--maxWorkers=3", "-w", "2", "--ci", "-t", "adds", "--testPathPatterns=math",
	})
	want := []string{"--ci", "-t", "adds", "--testPathPatterns=math"}
	if !slices.Equal(got, want) {
		t.Fatalf("FactArgs = %q, want %q", got, want)
	}
}

func listingFor(t *testing.T, configs ...map[string]any) jest.Listing {
	t.Helper()
	l := jest.Listing{Version: "30.5.2", Node: "v24.0.0", Arch: "x64", Global: json.RawMessage(`{"updateSnapshot":"none"}`)}
	for _, c := range configs {
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		l.Configs = append(l.Configs, raw)
	}
	return l
}

func TestSoleProjectRefusesSeveralProjectsAndAConfigThatResolvesInItsOwnWay(t *testing.T) {
	if _, err := jest.SoleProject(listingFor(t, map[string]any{"id": "a"}, map[string]any{"id": "b"})); err == nil {
		t.Error("two projects were accepted")
	}
	for key, value := range map[string]any{
		"snapshotResolver": "/r/snap.js", "resolver": "/r/resolver.js", "haste": map[string]any{"defaultPlatform": "ios", "platforms": []string{"ios"}},
	} {
		if _, err := jest.SoleProject(listingFor(t, map[string]any{"id": "a", key: value})); err == nil {
			t.Errorf("a config with its own %s was accepted", key)
		}
	}
	if _, err := jest.SoleProject(listingFor(t, map[string]any{"id": "a", "resolver": nil, "haste": map[string]any{"computeSha1": false, "throwOnModuleCollision": false}})); err != nil {
		t.Errorf("the default config: %v", err)
	}
}

func TestFactsChangeWithASetupFileOrItsImportButNotWithTheCheckoutPath(t *testing.T) {
	facts := func(root string) string {
		t.Helper()
		l := listingFor(t, map[string]any{
			"id": "x-" + root, "rootDir": root, "cacheDirectory": filepath.Join(root, ".cache"),
			"roots": []string{root}, "setupFiles": []string{filepath.Join(root, "setup.js")},
			"moduleNameMapper": [][]string{{"^@/(.*)$", filepath.Join(root, "src", "$1")}},
		})
		p, err := jest.SoleProject(l)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := p.Graph(root, "", time.Now)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(cfg.Global, []string{"setup.js"}) || !slices.Equal(cfg.Roots, []string{"."}) || len(cfg.ModuleNameMapper) != 1 {
			t.Fatalf("graph config %+v", cfg)
		}
		imports := func(string) ([]string, bool) { return []string{"helper.js"}, true }
		f, err := jest.Facts(root, l, p, imports, []string{"--ci"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if f.Lockfile == "" {
			t.Fatal("no lockfile digest")
		}
		return f.Config
	}
	project := func() string {
		root := t.TempDir()
		for name, body := range map[string]string{"setup.js": "require('./helper')\n", "helper.js": "1\n", "package.json": "{}\n", "package-lock.json": "{}\n"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}
	a, b := project(), project()
	base := facts(a)
	if facts(b) != base {
		t.Fatal("the same project in another checkout has another config digest")
	}
	for _, name := range []string{"setup.js", "helper.js"} {
		if err := os.WriteFile(filepath.Join(b, name), []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if facts(b) == base {
			t.Fatalf("editing %s left the config digest unchanged", name)
		}
		base = facts(b)
	}
}

func TestRelPathMatchesAProjectReachedThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on windows")
	}
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(real, "tests"), 0o750); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(real, "tests", "a.test.js")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{link, file}, {real, filepath.Join(link, "tests", "a.test.js")}, {real, file}} {
		if rel, err := jest.RelPath(c[0], c[1]); err != nil || rel != "tests/a.test.js" {
			t.Fatalf("RelPath(%s, %s) = %q, %v", c[0], c[1], rel, err)
		}
	}
	if _, err := jest.RelPath(link, filepath.Dir(real)); err == nil {
		t.Fatal("a path above the project was named inside it")
	}
}

func TestUserEnvKeysTwoJestProcessesOfOneEnvironmentAlike(t *testing.T) {
	first := []string{"PATH=/bin", "NODE_ENV=test", "TMPDIR=/tmp/jest-1", "VTC_JEST_REQUEST=/tmp/a/request.json", "VTC_JEST_EXE=/x", "JEST_JUNIT_OUTPUT_DIR=/o"}
	second := []string{"PATH=/bin", "NODE_ENV=test", "TMPDIR=/tmp/jest-2", "VTC_JEST_REQUEST=/tmp/b/request.json", "VTC_JEST_EXE=/x", "VTC_RESULTS=/r"}
	if got := jest.UserEnv(first); !slices.Equal(got, []string{"PATH=/bin", "NODE_ENV=test", "TMPDIR=/tmp/jest-1"}) {
		t.Fatalf("UserEnv = %q", got)
	}
	a, b := resultcache.EnvKey(jest.UserEnv(first)), resultcache.EnvKey(jest.UserEnv(second))
	if len(a) != 2 || !maps.Equal(a, b) {
		t.Fatalf("two runs of one environment key differently: %v %v", a, b)
	}
	if c := resultcache.EnvKey(jest.UserEnv(append(slices.Clone(first), "NODE_OPTIONS=--x"))); maps.Equal(a, c) {
		t.Fatal("a user variable did not change the key")
	}
}

func TestFileReaderFlagsAFileThatImportsAFilesystemModule(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"plain.js":  "const { add } = require('./math')\n",
		"cjs.js":    "const fs = require('fs')\n",
		"esm.ts":    "import { readFile } from 'node:fs/promises'\n",
		"dyn.js":    "const x = await import('fs-extra')\n",
		"other.js":  "const fsx = require('./fs')\n",
		"string.js": "const s = 'require(fs)'\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := &jest.FileReader{Root: root}
	for name, want := range map[string]bool{"plain.js": false, "cjs.js": true, "esm.ts": true, "dyn.js": true, "other.js": false, "string.js": false, "missing.js": true} {
		if got := r.Reads(name); got != want {
			t.Errorf("Reads(%s) = %v, want %v", name, got, want)
		}
	}
}
