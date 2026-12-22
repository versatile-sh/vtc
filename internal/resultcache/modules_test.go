package resultcache_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/resultcache"
)

func modulesProject(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	pkg := filepath.Join(root, "node_modules", "lib", "index.js")
	for p, text := range map[string]string{
		filepath.Join(root, ".git", "HEAD"): "ref\n", pkg: "module.exports = 1\n",
		filepath.Join(root, "node_modules", "@scope", "b", "i.js"): "b\n",
		filepath.Join(root, "node_modules", ".cache", "x"):         "1\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, pkg, filepath.Join(t.TempDir(), "memo")
}

func modules(t *testing.T, root, memo string) string {
	t.Helper()
	sum, err := resultcache.Modules(root, memo)
	if err != nil || sum == "" {
		t.Fatalf("digest %q, %v", sum, err)
	}
	return sum
}

func nextFileTime(t *testing.T) {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "probe")
	var first time.Time
	for range 1 << 20 {
		if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(probe)
		if err != nil {
			t.Fatal(err)
		}
		if first.IsZero() {
			first = info.ModTime()
		}
		if info.ModTime().After(first) {
			return
		}
	}
	t.Fatal("the file system gives every file the same time")
}

func TestModulesSeesAPackageEditedInPlaceWithItsOldTimes(t *testing.T) {
	root, pkg, memo := modulesProject(t)
	first := modules(t, root, memo)
	if again := modules(t, root, memo); again != first {
		t.Fatalf("an unchanged installation gave %s, then %s", first, again)
	}
	info, err := os.Stat(pkg)
	if err != nil {
		t.Fatal(err)
	}
	nextFileTime(t)
	if err := os.WriteFile(pkg, []byte("module.exports = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(pkg, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if changed := modules(t, root, memo); changed == first {
		t.Fatal("a package edited in place with its old size and times kept the digest")
	}
	if err := os.WriteFile(pkg, []byte("module.exports = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if back := modules(t, root, memo); back != first {
		t.Fatal("the same content gave another digest")
	}
}

func TestModulesLeavesOutTheCachesToolsWrite(t *testing.T) {
	root, _, memo := modulesProject(t)
	first := modules(t, root, memo)
	if err := os.WriteFile(filepath.Join(root, "node_modules", ".cache", "x"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := modules(t, root, memo); got != first {
		t.Fatal("a tool cache changed the digest")
	}
}

func TestModulesSeesALinkThatMoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows links need a privilege this test does not ask for")
	}
	root, _, memo := modulesProject(t)
	link := filepath.Join(root, "node_modules", "l")
	if err := os.Symlink("lib", link); err != nil {
		t.Fatal(err)
	}
	first := modules(t, root, memo)
	time.Sleep(time.Millisecond)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("@scope/b", link); err != nil {
		t.Fatal(err)
	}
	if got := modules(t, root, memo); got == first {
		t.Fatal("a moved link kept the digest")
	}
}
