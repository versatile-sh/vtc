package jsgraph

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

const (
	scanSchema = 1
	racyWindow = 2 * time.Second
)

type cacheEntry struct {
	At     stamp
	Sum    [sha256.Size]byte
	Refs   []ref
	Opaque string
}

type cacheFile struct {
	Schema  int
	Since   int64
	Entries map[string]cacheEntry
}

type store struct {
	path  string
	old   cacheFile
	since time.Time
	mu    sync.Mutex
	next  map[string]cacheEntry
	dirty bool
}

func openStore(dir, root string, since time.Time) *store {
	st := &store{since: since, next: map[string]cacheEntry{}}
	if dir == "" {
		return st
	}
	key := sha256.Sum256([]byte(root))
	st.path = filepath.Join(dir, "jsgraph", hex.EncodeToString(key[:12])+".gob")
	data, err := os.ReadFile(filepath.Clean(st.path))
	if err != nil {
		return st
	}
	var f cacheFile
	if gob.NewDecoder(bytes.NewReader(data)).Decode(&f) == nil && f.Schema == scanSchema {
		st.old = f
	}
	return st
}

func (st *store) fresh(at stamp) bool {
	if st.since.IsZero() || st.old.Since == 0 {
		return false
	}
	limit := st.old.Since - racyWindow.Nanoseconds()
	return at.Mtime < limit && at.Ctime < limit
}

func (st *store) scanFile(abs string) (scanned, error) {
	fi, err := os.Stat(abs)
	if err != nil {
		return scanned{}, err
	}
	at, stamped := stampOf(fi)
	old, has := st.old.Entries[abs]
	if stamped && has && old.At == at && st.fresh(at) {
		st.keep(abs, old, false)
		return scanned{Refs: old.Refs, Opaque: old.Opaque}, nil
	}
	data, err := os.ReadFile(filepath.Clean(abs))
	if err != nil {
		return scanned{}, err
	}
	sum := sha256.Sum256(data)
	res := scanned{Refs: old.Refs, Opaque: old.Opaque}
	if !has || old.Sum != sum {
		res = scan(string(data))
	}
	st.keep(abs, cacheEntry{At: at, Sum: sum, Refs: res.Refs, Opaque: res.Opaque}, true)
	return res, nil
}

func (st *store) keep(abs string, e cacheEntry, changed bool) {
	st.mu.Lock()
	st.next[abs] = e
	st.dirty = st.dirty || changed
	st.mu.Unlock()
}

func (st *store) scanAll(paths []string) ([]scanned, error) {
	out := make([]scanned, len(paths))
	errs := make([]error, len(paths))
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(paths)) {
		wg.Go(func() {
			for i := range work {
				out[i], errs[i] = st.scanFile(paths[i])
			}
		})
	}
	for i := range paths {
		work <- i
	}
	close(work)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (st *store) save() {
	if st.path == "" || (!st.dirty && len(st.next) == len(st.old.Entries)) {
		return
	}
	var since int64
	if !st.since.IsZero() {
		since = st.since.UnixNano()
	}
	var buf bytes.Buffer
	if gob.NewEncoder(&buf).Encode(cacheFile{Schema: scanSchema, Since: since, Entries: st.next}) != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(st.path), 0o750) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(st.path), ".jsgraph-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(buf.Bytes())
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), st.path) != nil {
		_ = os.Remove(tmp.Name())
	}
}
