package gobin

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func tinyModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module m\n\ngo 1.21\n", "a_test.go": "package m\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func binariesIn(t *testing.T, cache string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(cache, "*", "*"+testSuffix()))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func withLegacy(t *testing.T, dir, cache, user string) (int, string) {
	t.Helper()
	var out, errs bytes.Buffer
	args := []string{"-json", "-count=1", "./..."}
	code := Run(context.Background(), Request{Dir: dir, Args: args, Environ: os.Environ(), Now: time.Now, Stdout: &out, Stderr: &errs, Cache: cache, UserCache: user})
	return code, errs.String()
}

func TestRunMovesTheOldStoreOfItsCheckoutAndDeletesTheRestOnTheFirstRun(t *testing.T) {
	dir := tinyModule(t)
	cache, user := t.TempDir(), t.TempDir()
	r := Request{Dir: dir, Environ: os.Environ()}
	p, _ := parse([]string{"-json", "-count=1", "./..."})
	withLegacy(t, dir, cache, "")
	oldVtc, oldShinsoku := filepath.Join(user, "vtc", "testbin"), filepath.Join(user, "shinsoku", "testbin")
	if err := os.MkdirAll(oldVtc, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(cache, key(r, p)), filepath.Join(oldVtc, legacyKey(r, p))); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(oldVtc, strings.Repeat("a", 24), "big.test"), "other checkout")
	write(t, filepath.Join(oldShinsoku, strings.Repeat("b", 24), "big.test"), "other checkout")
	write(t, filepath.Join(user, "shinsoku", "results", "r"), "runner")
	fresh := t.TempDir()
	code, notice := withLegacy(t, dir, fresh, user)
	if code != 0 || len(binariesIn(t, fresh)) != 1 {
		t.Fatalf("exit %d, binaries %v", code, binariesIn(t, fresh))
	}
	if exists(oldVtc) || exists(oldShinsoku) {
		t.Fatalf("old stores kept: vtc %v shinsoku %v", exists(oldVtc), exists(oldShinsoku))
	}
	if read(filepath.Join(user, "shinsoku", "results", "r")) != "runner" || !strings.Contains(notice, "removed in the next") {
		t.Fatalf("results touched or no notice: %q", notice)
	}
}

func TestRunMovesTheOldStoreOfItsCheckoutFromTheShinsokuFolder(t *testing.T) {
	dir := tinyModule(t)
	cache, user := t.TempDir(), t.TempDir()
	r := Request{Dir: dir, Environ: os.Environ()}
	p, _ := parse([]string{"-json", "-count=1", "./..."})
	withLegacy(t, dir, cache, "")
	old := filepath.Join(user, "shinsoku", "testbin")
	if err := os.MkdirAll(old, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(cache, key(r, p)), filepath.Join(old, legacyKey(r, p))); err != nil {
		t.Fatal(err)
	}
	fresh := t.TempDir()
	withLegacy(t, dir, fresh, user)
	if len(binariesIn(t, fresh)) != 1 || exists(old) {
		t.Fatalf("binaries %v, old kept %v", binariesIn(t, fresh), exists(old))
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func TestMigrateLegacyMovesTheFoldersAndLeavesResults(t *testing.T) {
	u := t.TempDir()
	for _, n := range LegacyFolders {
		write(t, filepath.Join(u, "shinsoku", n, "a"), n)
	}
	write(t, filepath.Join(u, "shinsoku", "results", "r"), "runner")
	MigrateLegacy(u)
	for _, n := range LegacyFolders {
		if read(filepath.Join(u, "vtc", n, "a")) != n || exists(filepath.Join(u, "shinsoku", n)) {
			t.Fatalf("%s was not moved", n)
		}
	}
	if read(filepath.Join(u, "shinsoku", "results", "r")) != "runner" {
		t.Fatal("results was touched")
	}
}

func TestMigrateLegacyKeepsTheTargetOnACollision(t *testing.T) {
	u := t.TempDir()
	write(t, filepath.Join(u, "shinsoku", "golist", "a"), "old")
	write(t, filepath.Join(u, "shinsoku", "golist", "b"), "old")
	write(t, filepath.Join(u, "vtc", "golist", "a"), "new")
	MigrateLegacy(u)
	if read(filepath.Join(u, "vtc", "golist", "a")) != "new" || read(filepath.Join(u, "vtc", "golist", "b")) != "old" {
		t.Fatal("the target was overwritten or the missing entry was not moved")
	}
	if exists(filepath.Join(u, "shinsoku", "golist")) {
		t.Fatal("the legacy folder was left behind")
	}
}

func TestMigrateLegacyRunsOnce(t *testing.T) {
	u := t.TempDir()
	write(t, filepath.Join(u, "shinsoku", "golist", "a"), "1")
	MigrateLegacy(u)
	write(t, filepath.Join(u, "shinsoku", "golist", "b"), "2")
	MigrateLegacy(u)
	if !exists(filepath.Join(u, "shinsoku", "golist", "b")) || exists(filepath.Join(u, "vtc", "golist", "b")) {
		t.Fatal("a second run moved files again")
	}
}

func TestCopyStoreKeepsTheFilesAndTheirMode(t *testing.T) {
	from, to := filepath.Join(t.TempDir(), "s"), filepath.Join(t.TempDir(), "s")
	write(t, filepath.Join(from, "x.test"), "bin")
	if err := os.Chmod(filepath.Join(from, "x.test"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := copyStore(from, to); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(to, "x.test"))
	if err != nil || read(filepath.Join(to, "x.test")) != "bin" {
		t.Fatalf("%v %v", info, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v, want 0700", info.Mode().Perm())
	}
}

func TestRunTellsOnceThatTheLegacyMigrationEndsNextRelease(t *testing.T) {
	dir := tinyModule(t)
	user := t.TempDir()
	write(t, filepath.Join(user, "shinsoku", "goenv", "a"), "x")
	write(t, filepath.Join(user, "shinsoku", "results", "r"), "runner")
	_, first := withLegacy(t, dir, t.TempDir(), user)
	_, second := withLegacy(t, dir, t.TempDir(), user)
	if !strings.Contains(first, "removed in the next") || second != "" {
		t.Fatalf("first %q, second %q", first, second)
	}
	if read(filepath.Join(user, "vtc", "goenv", "a")) != "x" || read(filepath.Join(user, "shinsoku", "results", "r")) != "runner" {
		t.Fatal("goenv not moved or results touched")
	}
}
