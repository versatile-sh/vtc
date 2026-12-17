package resultcache

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DefaultMaxBytes is the size cap of a store opened with no cap.
const DefaultMaxBytes int64 = 512 << 20

// MaxStreamBytes caps each of the stdout and stderr an entry keeps; a file that printed more is never stored.
const MaxStreamBytes = 1 << 20

const staleTemp = time.Hour

// Entry is what replays one passing test file: its report fragment (paths relative to the root), its output and duration.
type Entry struct {
	Tool     Tool            `json:"tool"`
	File     string          `json:"file"`
	Fragment json.RawMessage `json:"fragment"`
	Stdout   []byte          `json:"stdout"`
	Stderr   []byte          `json:"stderr"`
	Duration time.Duration   `json:"duration"`
}

type record struct {
	Version int    `json:"version"`
	Key     string `json:"key"`
	Entry   Entry  `json:"entry"`
}

// Cache is a store of entries under one directory, one file per key, pruned least recently used first.
type Cache struct {
	dir string
	max int64
	now func() time.Time
}

// Dir is the store directory under a user cache directory, beside the other caches of vtc.
func Dir(userCache string) string {
	return filepath.Join(userCache, "vtc", "results")
}

// Open makes dir if needed, private to the current user (on Windows by an access list its entries inherit), and returns
// its store, capped at maxBytes (DefaultMaxBytes when not positive), timed by now.
func Open(dir string, maxBytes int64, now func() time.Time) (*Cache, error) {
	if dir == "" || now == nil {
		return nil, errors.New("result cache: a directory and a clock are needed")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("result cache: %w", err)
	}
	if err := private(dir); err != nil {
		return nil, fmt.Errorf("result cache: make %s private: %w", dir, err)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	return &Cache{dir: dir, max: maxBytes, now: now}, nil
}

func validKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	return !strings.ContainsFunc(key, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

func name(key string) string {
	return path.Join(key[:2], key)
}

func (c *Cache) root() (*os.Root, error) {
	r, err := os.OpenRoot(c.dir)
	if err != nil {
		return nil, fmt.Errorf("result cache: %w", err)
	}
	return r, nil
}

// Lookup returns the entry stored under key and marks it used; a missing, corrupt or foreign entry is a miss.
func (c *Cache) Lookup(key string) (Entry, bool) {
	if !validKey(key) {
		return Entry{}, false
	}
	r, err := c.root()
	if err != nil {
		return Entry{}, false
	}
	defer r.Close()
	data, err := r.ReadFile(name(key))
	if err != nil {
		return Entry{}, false
	}
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil || rec.Version != formatVersion || rec.Key != key || validate(rec.Entry) != nil {
		_ = r.Remove(name(key))
		return Entry{}, false
	}
	now := c.now()
	_ = r.Chtimes(name(key), now, now)
	return rec.Entry, true
}

// Store writes e under key atomically, only for a file whose every test ran; an entry that did not pass cleanly or
// exceeds the cap fails with ErrUncacheable.
func (c *Cache) Store(key string, e Entry) error {
	if !validKey(key) {
		return fmt.Errorf("%w: malformed key %q", ErrUncacheable, key)
	}
	if err := validate(e); err != nil {
		return err
	}
	data, err := json.Marshal(record{formatVersion, key, e})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	if int64(len(data)) > c.max {
		return fmt.Errorf("%w: %s is larger than the cache", ErrUncacheable, e.File)
	}
	r, err := c.root()
	if err != nil {
		return err
	}
	defer r.Close()
	if err := r.MkdirAll(key[:2], 0o700); err != nil {
		return fmt.Errorf("result cache: %w", err)
	}
	var suffix [8]byte
	_, _ = rand.Read(suffix[:])
	tmp := name(key) + "." + hex.EncodeToString(suffix[:]) + ".tmp"
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("result cache: %w", err)
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = r.Remove(tmp)
		return fmt.Errorf("result cache: %w", err)
	}
	if err := r.Rename(tmp, name(key)); err != nil {
		_ = r.Remove(tmp)
		return fmt.Errorf("result cache: %w", err)
	}
	return nil
}

// Forget drops the entry stored under key, for a run that ended badly while it was replayed.
func (c *Cache) Forget(key string) error {
	if !validKey(key) {
		return nil
	}
	r, err := c.root()
	if err != nil {
		return err
	}
	defer r.Close()
	if err := r.Remove(name(key)); err != nil && !errors.Is(err, iofs.ErrNotExist) {
		return fmt.Errorf("result cache: %w", err)
	}
	return nil
}

type stored struct {
	name string
	size int64
	used time.Time
}

// Prune removes the least recently used entries until the store fits its cap, and temporary files left by dead writers.
func (c *Cache) Prune() error {
	r, err := c.root()
	if err != nil {
		return err
	}
	defer r.Close()
	var files []stored
	var total int64
	now := c.now()
	err = iofs.WalkDir(r.FS(), ".", func(p string, d iofs.DirEntry, err error) error {
		if errors.Is(err, iofs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, iofs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if strings.HasSuffix(p, ".tmp") {
			if now.Sub(info.ModTime()) > staleTemp {
				_ = r.Remove(p)
			}
			return nil
		}
		files = append(files, stored{p, info.Size(), info.ModTime()})
		total += info.Size()
		return nil
	})
	if err != nil {
		return fmt.Errorf("result cache: prune: %w", err)
	}
	slices.SortFunc(files, func(a, b stored) int { return a.used.Compare(b.used) })
	for _, f := range files {
		if total <= c.max {
			break
		}
		if err := r.Remove(f.name); err != nil && !errors.Is(err, iofs.ErrNotExist) {
			return fmt.Errorf("result cache: prune: %w", err)
		}
		total -= f.size
	}
	return nil
}

func validate(e Entry) error {
	if !filepath.IsLocal(filepath.FromSlash(e.File)) || filepath.IsAbs(e.File) || strings.Contains(e.File, `\`) {
		return fmt.Errorf("%w: entry file %q is not a slash path under the root", ErrUncacheable, e.File)
	}
	if e.Duration < 0 {
		return fmt.Errorf("%w: negative duration", ErrUncacheable)
	}
	if len(e.Stdout) > MaxStreamBytes || len(e.Stderr) > MaxStreamBytes {
		return fmt.Errorf("%w: the output of %s is larger than %d bytes", ErrUncacheable, e.File, MaxStreamBytes)
	}
	switch e.Tool {
	case Jest:
		return jestPassed(e.File, e.Fragment)
	case Playwright:
		return playwrightPassed(e.File, e.Fragment)
	}
	return fmt.Errorf("%w: unknown tool %q", ErrUncacheable, e.Tool)
}
