package jest_test

import (
	"os"
	"path/filepath"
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
