package jest_test

import (
	"os"
	"path/filepath"
	"runtime"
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
		"plain.js":   "const a = require('./a')\n",
	}
	want := map[string]bool{"plain.js": false}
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
