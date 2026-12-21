package resultcache_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/resultcache"
)

func put(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ambientOf(t *testing.T, root string) string {
	t.Helper()
	sum, err := resultcache.Ambient(root)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func TestAmbientChangesWithEveryInstallInputNoImportNames(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, ".git", "HEAD"), "ref\n")
	put(t, filepath.Join(root, "packages", "ui", "index.js"), "1\n")
	put(t, filepath.Join(root, "node_modules", ".package-lock.json"), "{}\n")
	put(t, filepath.Join(root, "patches", "left-pad+1.0.0.patch"), "a\n")
	put(t, filepath.Join(root, ".env"), "A=1\n")
	put(t, filepath.Join(root, ".env.test"), "A=1\n")
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "@org"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "packages", "ui"), filepath.Join(root, "node_modules", "@org", "ui")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on windows")
		}
		t.Fatal(err)
	}
	last := ambientOf(t, root)
	if ambientOf(t, root) != last {
		t.Fatal("the digest of an unchanged install changed")
	}
	for _, c := range []struct{ what, file, body string }{
		{"the installed state a postinstall rewrote", filepath.Join(root, "node_modules", ".package-lock.json"), "{\"a\":1}\n"},
		{"a patch-package patch", filepath.Join(root, "patches", "left-pad+1.0.0.patch"), "b\n"},
		{"a .env file", filepath.Join(root, ".env"), "A=2\n"},
		{"a .env variant", filepath.Join(root, ".env.test"), "A=2\n"},
		{"a workspace package linked into node_modules", filepath.Join(root, "packages", "ui", "index.js"), "2\n"},
		{"a new file of a workspace package", filepath.Join(root, "packages", "ui", "more.js"), "3\n"},
	} {
		put(t, c.file, c.body)
		got := ambientOf(t, root)
		if got == last {
			t.Fatalf("%s changed and the digest did not", c.what)
		}
		last = got
	}
}

func TestAmbientRefusesAWorkspaceLinkOutsideTheCheckout(t *testing.T) {
	outside := t.TempDir()
	put(t, filepath.Join(outside, "index.js"), "1\n")
	root := t.TempDir()
	put(t, filepath.Join(root, ".git", "HEAD"), "ref\n")
	if err := os.MkdirAll(filepath.Join(root, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "node_modules", "shared")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on windows")
		}
		t.Fatal(err)
	}
	if _, err := resultcache.Ambient(root); !errors.Is(err, resultcache.ErrUncacheable) {
		t.Fatalf("Ambient = %v, want ErrUncacheable", err)
	}
}

func TestAmbientTrustsTheInstallRecordForWhatTheManagerStored(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, ".git", "HEAD"), "ref\n")
	stored := filepath.Join(root, "node_modules", ".pnpm", "x@1", "node_modules", "x", "index.js")
	put(t, stored, "1\n")
	record := filepath.Join(root, "node_modules", ".modules.yaml")
	put(t, record, "a: 1\n")
	if err := os.Symlink(filepath.Dir(stored), filepath.Join(root, "node_modules", "x")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on windows")
		}
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	settle := func() {
		t.Helper()
		for p := stored; p != filepath.Dir(root); p = filepath.Dir(p) {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	settle()
	recorded := old.Add(30 * time.Minute)
	if err := os.Chtimes(record, recorded, recorded); err != nil {
		t.Fatal(err)
	}
	last := ambientOf(t, root)
	put(t, stored, "2\n")
	if ambientOf(t, root) == last {
		t.Fatal("a stored package edited after the install changed nothing")
	}
	settle()
	if ambientOf(t, root) != last {
		t.Fatal("a file the install record covers was digested")
	}
}
