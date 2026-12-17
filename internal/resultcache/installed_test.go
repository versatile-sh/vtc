package resultcache_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/resultcache"
)

func installed(t *testing.T) string {
	t.Helper()
	root := project(t, map[string]string{
		"node_modules/a/index.js": "1", "node_modules/a/lib/x.js": "1", "node_modules/@s/b/index.js": "1",
		"node_modules/.package-lock.json": "{}", "node_modules/.cache/tool/x": "1",
	})
	old := time.Now().Add(-time.Hour)
	err := filepath.WalkDir(filepath.Join(root, "node_modules"), func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, old, old)
	})
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func ambient(t *testing.T, root string) string {
	t.Helper()
	sum, err := resultcache.Ambient(root)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func TestAmbientChangesWithAnInstalledFileEditedByHand(t *testing.T) {
	root := installed(t)
	before := ambient(t, root)
	for _, name := range []string{"a/index.js", "a/lib/x.js", "@s/b/index.js"} {
		if err := os.WriteFile(filepath.Join(root, "node_modules", filepath.FromSlash(name)), []byte("2"), 0o644); err != nil {
			t.Fatal(err)
		}
		after := ambient(t, root)
		if after == before {
			t.Errorf("editing node_modules/%s changed nothing", name)
		}
		before = after
	}
}

func TestEditedPackageNamesAFileNewerThanTheInstall(t *testing.T) {
	root := installed(t)
	if got, err := resultcache.EditedPackage(root); got != "" || err != nil {
		t.Fatalf("a fresh install: %q, %v", got, err)
	}
	if got, err := resultcache.EditedPackage(t.TempDir()); got != "" || err != nil {
		t.Fatalf("no node_modules: %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "a", "index.js"), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := resultcache.EditedPackage(root); got != "node_modules/a/index.js" || err != nil {
		t.Fatalf("an edited file: %q, %v", got, err)
	}
}

func TestAmbientChangesWithAFilePutIntoNodeModulesByHand(t *testing.T) {
	root := installed(t)
	for _, name := range []string{"a.js", "a/lib/y.js"} {
		before := ambient(t, root)
		if err := os.WriteFile(filepath.Join(root, "node_modules", filepath.FromSlash(name)), []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		if ambient(t, root) == before {
			t.Errorf("adding node_modules/%s changed nothing", name)
		}
	}
}

func TestAmbientIsTheSameForAnotherInstallOfTheSamePackages(t *testing.T) {
	a, b := installed(t), installed(t)
	if err := os.WriteFile(filepath.Join(b, "node_modules", ".cache", "tool", "x"), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ambient(t, a) != ambient(t, b) {
		t.Fatal("two installs of the same packages differ")
	}
}

func TestAmbientReadsEveryInstalledFileWithoutAnInstallRecord(t *testing.T) {
	root := installed(t)
	if err := os.Remove(filepath.Join(root, "node_modules", ".package-lock.json")); err != nil {
		t.Fatal(err)
	}
	before := ambient(t, root)
	file := filepath.Join(root, "node_modules", "a", "index.js")
	if err := os.WriteFile(file, []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if ambient(t, root) == before {
		t.Fatal("an edit with an old time changed nothing although no install record tells when the install ended")
	}
	if _, err := resultcache.Ambient(filepath.Join(root, "none")); !errors.Is(err, resultcache.ErrUncacheable) {
		t.Fatalf("a missing root: %v", err)
	}
}
