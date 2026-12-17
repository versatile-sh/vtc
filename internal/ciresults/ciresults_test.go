package ciresults_test

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/ciresults"
	"github.com/versatile-sh/vxc/kit/cache"
	"github.com/versatile-sh/vxc/test/resultcache"
)

var day = time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)

type machine struct {
	dir, root, engine string
	env               map[string]string
}

func engineOf(m machine) string {
	if m.engine != "" {
		return m.engine
	}
	return "engine 1"
}

func newMachine(t *testing.T) machine {
	t.Helper()
	return machine{dir: t.TempDir(), root: t.TempDir(), env: map[string]string{}}
}

func (m machine) lookup() resultcache.Results {
	return resultcache.Results{Root: m.root, Getenv: func(k string) (string, bool) { v, ok := m.env[k]; return v, ok }}
}

func keyFor(text string) cache.Key { return cache.Key(sha256.Sum256([]byte(text))) }

func (m machine) store(t *testing.T, pkg, source string, ins ...resultcache.Input) {
	t.Helper()
	r := m.lookup()
	r.Store = cache.Dir(m.dir)
	if err := r.Put(keyFor(source), ins, resultcache.Result{Package: pkg, Output: []byte("events of " + source), Elapsed: 1}); err != nil {
		t.Fatal(err)
	}
}

func (m machine) serves(source string) bool {
	r := m.lookup()
	r.Store = cache.Dir(m.dir)
	got, err := r.Get(keyFor(source), true)
	return err == nil && string(got.Output) == "events of "+source
}

func collect(t *testing.T, m machine, before ciresults.Snapshot, pkgs ...string) string {
	t.Helper()
	passed := map[string]bool{}
	for _, p := range pkgs {
		passed[p] = true
	}
	found, err := ciresults.Collect(ciresults.Run{Dir: m.dir, Before: before, Lookup: m.lookup(), Passed: passed, At: day})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "results.bin")
	if _, err := ciresults.Save(path, engineOf(m), found); err != nil {
		t.Fatal(err)
	}
	return path
}

func open(t *testing.T, path string) *ciresults.File {
	t.Helper()
	f, err := ciresults.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func restore(t *testing.T, path string) (machine, ciresults.Restored) {
	t.Helper()
	m := newMachine(t)
	f := open(t, path)
	got, err := ciresults.Restore(f, m.dir)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	return m, got
}

func TestARunsNewPassingResultsReplayOnAnotherMachine(t *testing.T) {
	m := newMachine(t)
	m.env["HOST"] = "one"
	m.store(t, "m/old", "old")
	before, err := ciresults.Look(m.dir)
	if err != nil {
		t.Fatal(err)
	}
	m.store(t, "m/a", "a", resultcache.Input{Op: "getenv", Name: "HOST"})
	m.store(t, "m/failed", "failed")
	path := collect(t, m, before, "m/a", "m/old")
	if got := open(t, path).Packages(); !slices.Equal(got, []string{"m/a"}) {
		t.Fatalf("the file holds %v, want m/a alone: m/old ran earlier and m/failed did not pass", got)
	}
	other, got := restore(t, path)
	if got != (ciresults.Restored{Results: 1}) {
		t.Fatalf("restored %+v", got)
	}
	other.env["HOST"] = "one"
	if !other.serves("a") {
		t.Fatal("the restored result is not served")
	}
	other.env["HOST"] = "two"
	if other.serves("a") {
		t.Fatal("the restored result is served although the variable the test read differs")
	}
}

func TestADamagedFileNeverReplaysADamagedResult(t *testing.T) {
	m := newMachine(t)
	m.store(t, "m/a", "a")
	m.store(t, "m/b", "b")
	path := collect(t, m, nil, "m/a", "m/b")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for n := range good {
		for _, bad := range [][]byte{append(slices.Clone(good[:n]), append([]byte{good[n] ^ 0x20}, good[n+1:]...)...), good[:n]} {
			if err := os.WriteFile(path, bad, 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := ciresults.Open(path)
			if err != nil {
				if !errors.Is(err, ciresults.ErrDamaged) {
					t.Fatalf("byte %d: %v", n, err)
				}
				continue
			}
			dir := filepath.Join(t.TempDir(), "r")
			got, err := ciresults.Restore(f, dir)
			_ = f.Close()
			if err != nil || got.Results+got.Damaged != 2 || got.Damaged == 0 {
				t.Fatalf("byte %d: restored %+v, %v", n, got, err)
			}
			m.dir = dir
			for _, source := range []string{"a", "b"} {
				r := m.lookup()
				r.Store = cache.Dir(dir)
				if res, err := r.Get(keyFor(source), true); err == nil && string(res.Output) != "events of "+source {
					t.Fatalf("byte %d: a damaged result is served: %q", n, res.Output)
				}
			}
		}
	}
}

func TestRestoreKeepsWhatTheFolderHolds(t *testing.T) {
	m := newMachine(t)
	m.store(t, "m/a", "a")
	path := collect(t, m, nil, "m/a")
	here := cache.Dir(m.dir).Path(keyFor("a"))
	if err := os.WriteFile(here, []byte("newer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ciresults.Restore(open(t, path), m.dir); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(here); string(got) != "newer" {
		t.Fatalf("an entry of the machine was replaced by %q", got)
	}
}

func join(t *testing.T, path, previous string, used []string, at time.Time, l ciresults.Limits, shards ...string) ciresults.Joined {
	t.Helper()
	var old *ciresults.File
	if previous != "" {
		old = open(t, previous)
	}
	files := make([]*ciresults.File, len(shards))
	for i, s := range shards {
		files[i] = open(t, s)
	}
	names := map[string]bool{}
	for _, u := range used {
		names[u] = true
	}
	got, err := ciresults.Join(path, old, files, names, at, l)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func shardOf(t *testing.T, pkg, source string) string {
	t.Helper()
	m := newMachine(t)
	m.store(t, pkg, source)
	return collect(t, m, nil, pkg)
}

func TestJoinGivesEveryMachineTheResultsOfAllShardsAndOfEarlierRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "results.bin")
	if got := join(t, path, "", nil, day, ciresults.DefaultLimits, shardOf(t, "m/a", "a1"), shardOf(t, "m/b", "b1")); got.Results != 2 || got.New != 2 || !got.Changed {
		t.Fatalf("first join %+v", got)
	}
	if got := join(t, path, path, []string{"m/b"}, day.Add(time.Hour), ciresults.DefaultLimits, shardOf(t, "m/a", "a2")); got.Results != 3 || got.New != 1 {
		t.Fatalf("second join %+v", got)
	}
	m, _ := restore(t, path)
	for _, source := range []string{"a1", "a2", "b1"} {
		if !m.serves(source) {
			t.Fatalf("%s is not served after two joins", source)
		}
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := join(t, path, path, []string{"m/a", "m/b"}, day.Add(2*time.Hour), ciresults.DefaultLimits); got.Changed || got.Results != 3 {
		t.Fatalf("a run that replayed everything changed the file: %+v", got)
	}
	if after, _ := os.ReadFile(path); !slices.Equal(before, after) {
		t.Fatal("the bytes changed")
	}
}

func TestJoinDropsTheResultsOfAnotherEngine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "results.bin")
	join(t, path, "", nil, day, ciresults.DefaultLimits, shardOf(t, "m/a", "a"), shardOf(t, "m/b", "b"))
	m := newMachine(t)
	m.engine = "engine 2"
	m.store(t, "m/c", "c")
	if got := join(t, path, path, []string{"m/a", "m/b"}, day, ciresults.DefaultLimits, collect(t, m, nil, "m/c"), shardOf(t, "m/d", "d")); got.Results != 1 {
		t.Fatalf("joined %+v, want the result of engine 2 alone", got)
	}
	if f := open(t, path); f.Engine != "engine 2" || !slices.Equal(f.Packages(), []string{"m/c"}) {
		t.Fatalf("the file is of %q and holds %v", f.Engine, f.Packages())
	}
}

func TestJoinDropsOldUnusedAndTooManyResults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "results.bin")
	previous := ""
	for i, source := range []string{"a1", "a2", "a3"} {
		join(t, path, previous, nil, day.Add(time.Duration(i)*time.Hour), ciresults.Limits{Runs: 2, Unused: 30 * 24 * time.Hour, Bytes: 1 << 20}, shardOf(t, "m/a", source))
		previous = path
	}
	m, _ := restore(t, path)
	if m.serves("a1") || !m.serves("a2") || !m.serves("a3") {
		t.Fatal("want the results of the two newest runs of m/a and no older one")
	}
	month := day.Add(31 * 24 * time.Hour)
	if got := join(t, path, path, nil, month, ciresults.DefaultLimits, shardOf(t, "m/b", "b")); got.Results != 1 {
		t.Fatalf("after a month without m/a the file holds %+v, want m/b alone", got)
	}
	if got := join(t, path, path, []string{"m/b"}, month, ciresults.Limits{Runs: 4, Unused: time.Hour, Bytes: 10}); got.Results != 0 {
		t.Fatalf("a file over its size holds %+v", got)
	}
}

func TestAMissingFileIsNotAnError(t *testing.T) {
	if _, err := ciresults.Open(filepath.Join(t.TempDir(), "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("got %v", err)
	}
	if got, err := ciresults.Look(filepath.Join(t.TempDir(), "none")); err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	if !strings.Contains(ciresults.ErrDamaged.Error(), "damaged") {
		t.Fatal("the error does not say what is wrong")
	}
}
