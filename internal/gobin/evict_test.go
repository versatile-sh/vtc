package gobin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var epoch = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func keyName(i int) string { return strings.Repeat(string(rune('a'+i)), keyNameSize) }

func addStore(t *testing.T, root string, i int, used time.Time, size int) string {
	t.Helper()
	dir := filepath.Join(root, keyName(i))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.test"), make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	markUsed(dir, "-race", used)
	recordSize(dir)
	return dir
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestEvictRemovesAStoreUnusedForMaxAge(t *testing.T) {
	root := t.TempDir()
	stale := addStore(t, root, 0, epoch.Add(-MaxAge-time.Hour), 10)
	fresh := addStore(t, root, 1, epoch.Add(-MaxAge+time.Hour), 10)
	Evict(root, "", epoch, DefaultMaxBytes)
	if exists(stale) || !exists(fresh) {
		t.Fatalf("stale=%v fresh=%v", exists(stale), exists(fresh))
	}
}

func TestEvictAgesAStoreWithoutStampByItsDirectoryTime(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, keyName(0))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	old := epoch.Add(-2 * MaxAge)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	Evict(root, "", epoch, DefaultMaxBytes)
	if exists(dir) {
		t.Fatal("an old store with no stamp was kept")
	}
}

func TestEvictRemovesLeastRecentlyUsedOverTheCap(t *testing.T) {
	root := t.TempDir()
	oldest := addStore(t, root, 0, epoch.Add(-5*time.Hour), 100)
	middle := addStore(t, root, 1, epoch.Add(-3*time.Hour), 100)
	newest := addStore(t, root, 2, epoch.Add(-2*time.Hour), 100)
	Evict(root, "", epoch, 250)
	if exists(oldest) || !exists(middle) || !exists(newest) {
		t.Fatalf("oldest=%v middle=%v newest=%v", exists(oldest), exists(middle), exists(newest))
	}
}

func TestEvictSparesAStoreUsedWithinTheGraceOverTheCap(t *testing.T) {
	root := t.TempDir()
	busy := addStore(t, root, 0, epoch.Add(-time.Minute), 100)
	Evict(root, "", epoch, 10)
	if !exists(busy) {
		t.Fatal("a store used a minute ago was evicted by size")
	}
}

func TestEvictNeverRemovesTheCurrentStore(t *testing.T) {
	root := t.TempDir()
	dir := addStore(t, root, 0, epoch.Add(-3*MaxAge), 100)
	other := addStore(t, root, 1, epoch.Add(-5*time.Hour), 100)
	Evict(root, keyName(0), epoch, 10)
	if !exists(dir) || exists(other) {
		t.Fatalf("current=%v other=%v", exists(dir), exists(other))
	}
}

func TestEvictIgnoresWhatIsNotAStore(t *testing.T) {
	root := t.TempDir()
	foreign := filepath.Join(root, "notes")
	if err := os.MkdirAll(foreign, 0o750); err != nil {
		t.Fatal(err)
	}
	Evict(root, "", epoch.Add(100*MaxAge), 1)
	if !exists(foreign) {
		t.Fatal("a folder that is not a store was removed")
	}
}

func TestClearRemovesEveryStore(t *testing.T) {
	root := t.TempDir()
	addStore(t, root, 0, epoch, 10)
	addStore(t, root, 1, epoch, 10)
	if got := Clear(root); got.Stores != 2 || got.Bytes != 20 || exists(root) {
		t.Fatalf("freed %+v, root kept %v", got, exists(root))
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"512": 512, "1K": 1 << 10, "10G": 10 << 30, "10GB": 10 << 30, "10GiB": 10 << 30, "1.5M": 3 << 19} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Fatalf("%q: %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "B", "-1G", "0", "abc", "1X", "NaN", "99999999T"} {
		if _, err := ParseSize(in); err == nil {
			t.Fatalf("%q parsed", in)
		}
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
	write(t, filepath.Join(u, "shinsoku", "testbin", keyName(0), "f"), "old")
	write(t, filepath.Join(u, "shinsoku", "testbin", keyName(1), "f"), "old")
	write(t, filepath.Join(u, "vtc", "testbin", keyName(0), "f"), "new")
	MigrateLegacy(u)
	if read(filepath.Join(u, "vtc", "testbin", keyName(0), "f")) != "new" || read(filepath.Join(u, "vtc", "testbin", keyName(1), "f")) != "old" {
		t.Fatal("the target was overwritten or the missing store was not moved")
	}
	if exists(filepath.Join(u, "shinsoku", "testbin")) {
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

func TestMigratedStoreWithNoCheckoutFileFollowsTheAgeRule(t *testing.T) {
	u := t.TempDir()
	dir := filepath.Join(u, "shinsoku", "testbin", keyName(0))
	write(t, filepath.Join(dir, "x.test"), "bin")
	old := epoch.Add(-2 * MaxAge)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	MigrateLegacy(u)
	Evict(filepath.Join(u, "vtc", "testbin"), "", epoch, DefaultMaxBytes)
	if exists(filepath.Join(u, "vtc", "testbin", keyName(0))) {
		t.Fatal("the migrated store was not evicted by age")
	}
}

func TestInspectListsEachStoreNewestFirst(t *testing.T) {
	root := t.TempDir()
	addStore(t, root, 0, epoch.Add(-time.Hour), 10)
	addStore(t, root, 1, epoch, 30)
	got := Inspect(root)
	if len(got) != 2 || got[0].Key != keyName(1) || got[0].Bytes != 30 || got[0].Binaries != 1 || got[0].Flags != "-race" {
		t.Fatalf("%+v", got)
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
	if err != nil || read(filepath.Join(to, "x.test")) != "bin" || info.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", info, err)
	}
}
