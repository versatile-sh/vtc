// Package ciresults carries the passing results of the vxtest engine between CI machines in one file: an index with its own
// checksum, then the entries, each with a checksum, so that a damaged part is left out and its tests run.
package ciresults

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vxc/kit/cache"
	"github.com/versatile-sh/vxc/test/resultcache"
)

const (
	magic     = "vtc-results-1"
	maxIndex  = 64 << 20
	maxHeader = 128
)

// ErrDamaged reports a file whose index cannot be trusted; nothing of it is used.
var ErrDamaged = errors.New("damaged results file")

// Entry is one file of the engine's result folder: its key, its size and the SHA-256 of its bytes.
type Entry struct {
	Key    string `json:"key"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Result is one passing run of a package: the entries that replay it in the order they are written, when it was stored and
// when a run last used its package.
type Result struct {
	Package string    `json:"package"`
	Stored  time.Time `json:"stored"`
	Used    time.Time `json:"used"`
	Entries []Entry   `json:"entries"`
}

func (r Result) bytes() int64 {
	var n int64
	for _, e := range r.Entries {
		n += e.Size
	}
	return n
}

func (r Result) entry() string { return r.Entries[len(r.Entries)-1].Key }

type index struct {
	Engine  string   `json:"engine"`
	Results []Result `json:"results"`
	Blobs   []Entry  `json:"blobs"`
}

func blobOf(e Entry) string { return e.Key + " " + e.SHA256 }

func validEntry(e Entry) bool {
	raw, err := hex.DecodeString(e.Key)
	return err == nil && len(raw) == sha256.Size && e.Key == strings.ToLower(e.Key) && e.Size >= 0
}

// File is an open results file whose index is sound; its entries are checked as they are read.
type File struct {
	f      *os.File
	closed bool
	// Engine is the version of the engine that stored the results: another one may key or judge them otherwise.
	Engine  string
	Results []Result
	at      map[string]int64
	size    map[string]int64
}

// Open reads the index of the file at path. A missing file is fs.ErrNotExist, one that cannot be trusted ErrDamaged.
func Open(path string) (*File, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	out, err := read(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

func read(f *os.File) (*File, error) {
	br := bufio.NewReader(io.LimitReader(f, maxHeader+maxIndex))
	head, err := br.ReadString('\n')
	words := strings.Fields(head)
	if err != nil || len(words) != 3 || words[0] != magic {
		return nil, ErrDamaged
	}
	n, err := strconv.ParseInt(words[1], 10, 64)
	if err != nil || n < 0 || n > maxIndex {
		return nil, ErrDamaged
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(br, raw); err != nil || digest(raw) != words[2] {
		return nil, ErrDamaged
	}
	var ix index
	if json.Unmarshal(raw, &ix) != nil {
		return nil, ErrDamaged
	}
	out := &File{f: f, at: map[string]int64{}, size: map[string]int64{}}
	at := int64(len(head)) + n
	for _, b := range ix.Blobs {
		if !validEntry(b) {
			return nil, ErrDamaged
		}
		out.at[blobOf(b)], out.size[blobOf(b)] = at, b.Size
		at += b.Size
	}
	for _, r := range ix.Results {
		if r.Package == "" || len(r.Entries) == 0 {
			return nil, ErrDamaged
		}
		for _, e := range r.Entries {
			if size, ok := out.size[blobOf(e)]; !ok || size != e.Size {
				return nil, ErrDamaged
			}
		}
	}
	out.Engine, out.Results = ix.Engine, ix.Results
	return out, nil
}

// Close closes the file.
func (f *File) Close() error {
	if f.closed {
		return nil
	}
	f.closed = true
	return f.f.Close()
}

func (f *File) blob(e Entry) ([]byte, error) {
	at, ok := f.at[blobOf(e)]
	if !ok {
		return nil, ErrDamaged
	}
	info, err := f.f.Stat()
	if err != nil {
		return nil, err
	}
	if at+e.Size > info.Size() {
		return nil, ErrDamaged
	}
	data := make([]byte, e.Size)
	if _, err := f.f.ReadAt(data, at); err != nil && e.Size > 0 {
		return nil, err
	}
	if digest(data) != e.SHA256 {
		return nil, ErrDamaged
	}
	return data, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Restored counts what Restore put into the engine's folder and what it left out because its bytes were damaged.
type Restored struct {
	Results int
	Damaged int
}

// Restore writes the results of f into dir, the engine's result folder, every file by rename and the one that makes a
// result reachable last. An entry already there is kept; a result with a damaged entry is left out whole.
func Restore(f *File, dir string) (Restored, error) {
	var out Restored
	for _, r := range f.Results {
		blobs := make([][]byte, len(r.Entries))
		sound := true
		for i, e := range r.Entries {
			data, err := f.blob(e)
			if err != nil {
				sound = false
				break
			}
			blobs[i] = data
		}
		if !sound {
			out.Damaged++
			continue
		}
		for i, e := range r.Entries {
			key, _ := keyOf(e.Key)
			if _, err := os.Lstat(cache.Dir(dir).Path(key)); err == nil {
				continue
			}
			if err := cache.Dir(dir).Put(key, blobs[i]); err != nil {
				return out, err
			}
		}
		out.Results++
	}
	return out, nil
}

func keyOf(text string) (cache.Key, bool) {
	raw, err := hex.DecodeString(text)
	if err != nil || len(raw) != sha256.Size {
		return cache.Key{}, false
	}
	return cache.Key(raw), true
}

type stamp struct {
	size int64
	at   time.Time
}

// Snapshot is what the engine's result folder held at one moment.
type Snapshot map[cache.Key]stamp

// Look returns what dir, the engine's result folder, holds now; a missing folder holds nothing.
func Look(dir string) (Snapshot, error) {
	out := Snapshot{}
	folders, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, d := range folders {
		if !d.IsDir() || len(d.Name()) != 2 {
			continue
		}
		files, err := os.ReadDir(filepath.Join(dir, d.Name()))
		if err != nil {
			return nil, err
		}
		for _, e := range files {
			key, ok := keyOf(e.Name())
			info, err := e.Info()
			if ok && err == nil && info.Mode().IsRegular() && strings.HasPrefix(e.Name(), d.Name()) {
				out[key] = stamp{info.Size(), info.ModTime()}
			}
		}
	}
	return out, nil
}

type readKeys struct {
	cache.Dir
	keys  []cache.Key
	blobs [][]byte
}

func (r *readKeys) Get(k cache.Key) ([]byte, bool, error) {
	b, ok, err := r.Dir.Get(k)
	if ok && err == nil {
		r.keys, r.blobs = append(r.keys, k), append(r.blobs, b)
	}
	return b, ok, err
}

func (r *readKeys) Put(cache.Key, []byte) error { return errors.New("read only") }

// Run describes the run whose results Collect looks for: the folder, what it held before, how the engine looks results up
// (its Store is replaced), the packages that passed and the time.
type Run struct {
	Dir    string
	Before Snapshot
	Lookup resultcache.Results
	Passed map[string]bool
	At     time.Time
}

// Found is a result of a run with the bytes of its entries.
type Found struct {
	Result
	blobs [][]byte
}

// Collect returns the results the run stored that the engine would serve again now, and nothing of a package that did not pass.
func Collect(r Run) ([]Found, error) {
	now, err := Look(r.Dir)
	if err != nil {
		return nil, err
	}
	var fresh []cache.Key
	for k, s := range now {
		if old, had := r.Before[k]; !had || old != s {
			fresh = append(fresh, k)
		}
	}
	slices.SortFunc(fresh, func(a, b cache.Key) int { return bytes.Compare(a[:], b[:]) })
	var out []Found
	for _, k := range fresh {
		if !namesInputs(cache.Dir(r.Dir).Path(k)) {
			continue
		}
		seen := &readKeys{Dir: cache.Dir(r.Dir)}
		look := r.Lookup
		look.Store = seen
		res, err := look.Get(k, true)
		if err != nil || res.Package == "" || !r.Passed[res.Package] {
			continue
		}
		one := Found{Result: Result{Package: res.Package, Stored: r.At, Used: r.At}}
		for i := len(seen.keys) - 1; i >= 0; i-- {
			one.Entries = append(one.Entries, Entry{Key: seen.keys[i].String(), Size: int64(len(seen.blobs[i])), SHA256: digest(seen.blobs[i])})
			one.blobs = append(one.blobs, seen.blobs[i])
		}
		out = append(out, one)
	}
	return out, nil
}

func namesInputs(path string) bool {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 7)
	n, _ := io.ReadFull(f, head)
	text := string(head[:n])
	return text == "null" || text == "[]" || text == `[{"op":`
}

// Save writes the results that engine, a version, stored in one run to path and returns the SHA-256 of the file.
func Save(path, engine string, found []Found) (string, error) {
	w := newWriter(engine)
	for _, f := range found {
		blobs := f.blobs
		w.add(f.Result, func(i int) ([]byte, error) { return blobs[i], nil })
	}
	return w.write(path, nil)
}

// Limits bounds a joined file: the runs of one package whose results it keeps, how long an unused result stays, and the bytes.
type Limits struct {
	Runs   int
	Unused time.Duration
	Bytes  int64
}

// DefaultLimits keeps the results of the four newest runs of a package, drops one no run used for 30 days and holds 512 MiB.
var DefaultLimits = Limits{Runs: 4, Unused: 30 * 24 * time.Hour, Bytes: 512 << 20}

// Joined counts the results of a joined file, the ones that are new in it and the ones left out as damaged.
type Joined struct {
	Results int
	New     int
	Damaged int
	Changed bool
}

type source struct {
	Result
	from *File
	old  bool
}

// Join writes to path the results of previous (nil for none) and of the shards of one run that the engine of the first shard
// stored, within l; used names the packages the run passed or replayed. It leaves path alone when nothing changed but the time of use, and closes previous before it replaces path.
func Join(path string, previous *File, shards []*File, used map[string]bool, now time.Time, l Limits) (Joined, error) {
	var all []source
	var out Joined
	take := func(f *File, old bool) {
		for _, r := range f.Results {
			sound := !slices.ContainsFunc(r.Entries, func(e Entry) bool { _, err := f.blob(e); return err != nil })
			if !sound {
				out.Damaged++
				continue
			}
			if !old {
				r.Stored = now
			}
			if used[r.Package] || !old {
				r.Used = now
			}
			all = append(all, source{r, f, old})
		}
	}
	engine := ""
	if previous != nil {
		engine = previous.Engine
	}
	if len(shards) > 0 {
		engine = shards[0].Engine
	}
	if previous != nil && previous.Engine == engine {
		take(previous, true)
	}
	for _, f := range shards {
		if f.Engine == engine {
			take(f, false)
		}
	}
	slices.SortStableFunc(all, func(a, b source) int {
		return cmp.Or(b.Stored.Compare(a.Stored), strings.Compare(a.Package, b.Package), strings.Compare(a.entry(), b.entry()))
	})
	seen, runs, last := map[string]bool{}, map[string]int{}, map[string]time.Time{}
	all = slices.DeleteFunc(all, func(s source) bool {
		if seen[s.entry()] || now.Sub(s.Used) > l.Unused {
			return true
		}
		if runs[s.Package] == 0 || !last[s.Package].Equal(s.Stored) {
			if runs[s.Package] >= l.Runs {
				return true
			}
			runs[s.Package]++
			last[s.Package] = s.Stored
		}
		seen[s.entry()] = true
		return false
	})
	slices.SortStableFunc(all, func(a, b source) int { return cmp.Or(b.Used.Compare(a.Used), b.Stored.Compare(a.Stored)) })
	var total int64
	for i, s := range all {
		if total += s.bytes(); total > l.Bytes {
			all = all[:i]
			break
		}
	}
	w := newWriter(engine)
	kept := 0
	for _, s := range all {
		if s.old {
			kept++
		} else {
			out.New++
		}
		w.add(s.Result, func(i int) ([]byte, error) { return s.from.blob(s.Entries[i]) })
	}
	out.Results = len(all)
	out.Changed = previous == nil || out.New > 0 || kept != len(previous.Results) || slices.ContainsFunc(all, func(s source) bool { return stale(previous, s.Result, l) })
	if !out.Changed {
		return out, nil
	}
	_, err := w.write(path, previous)
	return out, err
}

func stale(previous *File, r Result, l Limits) bool {
	return slices.ContainsFunc(previous.Results, func(p Result) bool {
		return p.Package == r.Package && p.Stored.Equal(r.Stored) && r.Used.Sub(p.Used) > l.Unused/4
	})
}

type writer struct {
	ix    index
	blobs []func() ([]byte, error)
	have  map[string]bool
}

func newWriter(engine string) *writer {
	return &writer{ix: index{Engine: engine}, have: map[string]bool{}}
}

func (w *writer) add(r Result, blob func(i int) ([]byte, error)) {
	w.ix.Results = append(w.ix.Results, r)
	for i, e := range r.Entries {
		if !w.have[blobOf(e)] {
			w.have[blobOf(e)] = true
			w.ix.Blobs = append(w.ix.Blobs, e)
			w.blobs = append(w.blobs, func() ([]byte, error) { return blob(i) })
		}
	}
}

func (w *writer) write(path string, replaced *File) (sum string, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	raw, err := json.Marshal(w.ix)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	to := bufio.NewWriterSize(io.MultiWriter(tmp, h), 1<<20)
	if _, err = fmt.Fprintf(to, "%s %d %s\n%s", magic, len(raw), digest(raw), raw); err != nil {
		return "", err
	}
	for _, blob := range w.blobs {
		data, err := blob()
		if err != nil {
			return "", err
		}
		if _, err := to.Write(data); err != nil {
			return "", err
		}
	}
	if err = to.Flush(); err != nil {
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if replaced != nil {
		if err = replaced.Close(); err != nil {
			return "", err
		}
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Packages returns the sorted packages f holds a result of.
func (f *File) Packages() []string {
	names := map[string]bool{}
	for _, r := range f.Results {
		names[r.Package] = true
	}
	return slices.Sorted(maps.Keys(names))
}
