package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const storeKey = "aaaaaaaaaaaaaaaaaaaaaaaa"

func seedStore(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, storeKey)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"x.test": 100, ".flags": 0} {
		text := "-race"
		if size > 0 {
			text = strings.Repeat("x", size)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

type cacheFixture struct {
	dir, user, local, legacy, runner string
}

func newCacheFixture(t *testing.T) cacheFixture {
	t.Helper()
	f := cacheFixture{dir: setup(t), user: t.TempDir()}
	f.local = filepath.Join(f.dir, ".vxc", "vtc", "testbin")
	f.legacy = filepath.Join(f.user, "vtc", "testbin")
	f.runner = filepath.Join(f.user, "shinsoku", "results")
	seedStore(t, f.local)
	if err := os.WriteFile(filepath.Join(f.dir, ".vxc", "vtc", "other"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	seedStore(t, f.legacy)
	seedStore(t, filepath.Join(f.user, "shinsoku", "testbin"))
	if err := os.MkdirAll(f.runner, 0o750); err != nil {
		t.Fatal(err)
	}
	return f
}

func present(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestCacheStatusListsLocalAndLegacyStores(t *testing.T) {
	f := newCacheFixture(t)
	r := cli(t, newEnv(t, f.dir, "XDG_CACHE_HOME="+f.user), "cache", "status", "--json")
	var doc struct {
		Stores []struct {
			Key, Flags string
			Binaries   int
			Bytes      int64
		}
		Legacy []struct{ Key string }
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || r.code != 0 {
		t.Fatalf("%d %v %s %s", r.code, err, r.stdout, r.stderr)
	}
	if len(doc.Stores) != 1 || doc.Stores[0].Flags != "-race" || doc.Stores[0].Binaries != 1 || doc.Stores[0].Bytes != 100 || len(doc.Legacy) != 2 {
		t.Fatalf("%+v", doc)
	}
	if text := cli(t, newEnv(t, f.dir, "XDG_CACHE_HOME="+f.user), "cache", "status").stdout; !strings.Contains(text, "1 test binary store") || !strings.Contains(text, "clean --all") {
		t.Fatalf("%s", text)
	}
}

func TestCleanRemovesTheWholeProjectFolderOnly(t *testing.T) {
	f := newCacheFixture(t)
	r := cli(t, newEnv(t, f.dir, "XDG_CACHE_HOME="+f.user), "clean")
	if r.code != 0 || !strings.Contains(r.stdout, "freed") || present(filepath.Join(f.dir, ".vxc", "vtc")) || !present(f.legacy) {
		t.Fatalf("%d %s %s", r.code, r.stdout, r.stderr)
	}
}

func TestCleanAllAlsoRemovesLegacyStoresButNeverResults(t *testing.T) {
	f := newCacheFixture(t)
	r := cli(t, newEnv(t, f.dir, "XDG_CACHE_HOME="+f.user), "clean", "--all")
	if r.code != 0 || !strings.Contains(r.stdout, "2 test binary stores of the user cache") || present(f.local) || present(f.legacy) || present(filepath.Join(f.user, "shinsoku", "testbin")) {
		t.Fatalf("%d %s %s", r.code, r.stdout, r.stderr)
	}
	if !present(f.runner) {
		t.Fatal("results was removed")
	}
}

func TestCacheNeedsAVerb(t *testing.T) {
	f := newCacheFixture(t)
	if r := cli(t, newEnv(t, f.dir), "cache"); r.code == 0 {
		t.Fatalf("%d %s", r.code, r.stdout)
	}
}

func TestGoTestWithReuseKeepsBinariesInTheProjectAndIgnoresThem(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module m\n\ngo 1.21\n")
	write("a_test.go", "package m\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")
	cache := t.TempDir()
	r := cli(t, newEnv(t, dir, "XDG_CACHE_HOME="+cache), "go-test", "-json", "-count=1", "./...")
	if r.code != 0 {
		t.Fatalf("%d %s %s", r.code, r.stdout, r.stderr)
	}
	got, err := os.ReadFile(filepath.Join(dir, ".vxc", ".gitignore"))
	if err != nil || string(got) != "*\n" {
		t.Fatalf("gitignore %q %v", got, err)
	}
	if bins, _ := filepath.Glob(filepath.Join(dir, ".vxc", "vtc", "testbin", "*", "*.test*")); len(bins) != 1 {
		t.Fatalf("project binaries %v", bins)
	}
	if present(filepath.Join(cache, "vtc", "testbin")) {
		t.Fatal("binaries went to the user cache")
	}
}

func TestGoTestWarnsOnAnInvalidTestbinSize(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module m\n\ngo 1.21\n", "a_test.go": "package m\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := cli(t, newEnv(t, dir, "XDG_CACHE_HOME="+t.TempDir(), "VTC_TESTBIN_MAX_SIZE=lots"), "go-test", "-json", "-count=1", "./...")
	if r.code != 0 || !strings.Contains(r.stderr, "VTC_TESTBIN_MAX_SIZE") {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
}
