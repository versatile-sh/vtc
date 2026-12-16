package gobin

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DefaultMaxBytes is the size the kept test binaries may reach before the least recently used stores are removed.
const DefaultMaxBytes int64 = 10 << 30

// MaxAge is how long a store may go unused before it is removed.
const MaxAge = 7 * 24 * time.Hour

const (
	inUseGrace  = time.Hour
	usedFile    = ".used"
	sizeFile    = ".size"
	flagsFile   = ".flags"
	keyNameSize = 24
)

// Freed is what an eviction removed.
type Freed struct {
	Stores int
	Bytes  int64
}

// Add returns the sum of two results.
func (f Freed) Add(o Freed) Freed { return Freed{f.Stores + o.Stores, f.Bytes + o.Bytes} }

type store struct {
	name string
	used time.Time
	size int64
}

// ParseSize reads a byte count such as 512M, 10G or 10GiB; K, M, G and T are powers of 1024.
func ParseSize(s string) (int64, error) {
	v := strings.ToUpper(strings.TrimSpace(s))
	v = strings.TrimSuffix(strings.TrimSuffix(v, "B"), "I")
	mult := int64(1)
	if n := len(v); n > 0 {
		if i := strings.IndexByte("KMGT", v[n-1]); i >= 0 {
			mult, v = int64(1)<<(10*(i+1)), v[:n-1]
		}
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(f) || f <= 0 || f*float64(mult) >= 1<<62 {
		return 0, fmt.Errorf("%q is not a positive size such as 512M or 10G", s)
	}
	return int64(f * float64(mult)), nil
}

// Clear removes root and every store in it.
func Clear(root string) Freed {
	var freed Freed
	for _, st := range Inspect(root) {
		freed.Stores++
		freed.Bytes += st.Bytes
	}
	if os.RemoveAll(root) != nil {
		return Freed{}
	}
	return freed
}

// Info describes one kept store: the build flags it was made with, its binaries, their size and its last use.
type Info struct {
	Key      string
	Flags    string
	Binaries int
	Bytes    int64
	Used     time.Time
}

// Inspect lists the stores under root, most recently used first.
func Inspect(root string) []Info {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []Info
	for _, e := range ents {
		if !e.IsDir() || !isKey(e.Name()) {
			continue
		}
		dir := filepath.Join(root, e.Name())
		n, size := measure(dir)
		flags, _ := os.ReadFile(filepath.Clean(filepath.Join(dir, flagsFile)))
		out = append(out, Info{Key: e.Name(), Flags: string(flags), Binaries: n, Bytes: size, Used: readUsed(dir)})
	}
	slices.SortFunc(out, func(a, b Info) int { return b.Used.Compare(a.Used) })
	return out
}

func isKey(name string) bool {
	if len(name) != keyNameSize {
		return false
	}
	return strings.Trim(name, "0123456789abcdef") == ""
}

func markUsed(dir, flags string, now time.Time) {
	if flags != "" {
		_ = os.WriteFile(filepath.Join(dir, flagsFile), []byte(flags), 0o600)
	}
	_ = os.WriteFile(filepath.Join(dir, usedFile), []byte(now.UTC().Format(time.RFC3339Nano)), 0o600)
}

func measure(dir string) (int, int64) {
	var count int
	var total int64
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, e := range ents {
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if info, err := e.Info(); err == nil {
			count++
			total += info.Size()
		}
	}
	return count, total
}

func recordSize(dir string) int64 {
	_, n := measure(dir)
	_ = os.WriteFile(filepath.Join(dir, sizeFile), []byte(strconv.FormatInt(n, 10)), 0o600)
	return n
}

func readSize(dir string) int64 {
	if b, err := os.ReadFile(filepath.Clean(filepath.Join(dir, sizeFile))); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && n >= 0 {
			return n
		}
	}
	return recordSize(dir)
}

func readUsed(dir string) time.Time {
	if b, err := os.ReadFile(filepath.Clean(filepath.Join(dir, usedFile))); err == nil {
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b))); err == nil {
			return t
		}
	}
	if info, err := os.Stat(dir); err == nil {
		return info.ModTime()
	}
	return time.Time{}
}

// Evict removes the stores of root unused for MaxAge, then the least recently used ones until the rest fits maxBytes.
// The store named keep and any store used within the last hour stay; errors are ignored.
func Evict(root, keep string, now time.Time, maxBytes int64) Freed {
	var freed Freed
	ents, err := os.ReadDir(root)
	if err != nil {
		return freed
	}
	remove := func(s store) {
		if os.RemoveAll(filepath.Join(root, s.name)) == nil {
			freed.Stores++
			freed.Bytes += s.size
		}
	}
	var live []store
	var total int64
	for _, e := range ents {
		if !e.IsDir() || !isKey(e.Name()) {
			continue
		}
		dir := filepath.Join(root, e.Name())
		sweepTmp(dir, now)
		s := store{name: e.Name(), used: readUsed(dir), size: readSize(dir)}
		switch {
		case s.name == keep:
			total += s.size
		case now.Sub(s.used) > MaxAge:
			remove(s)
		default:
			live = append(live, s)
			total += s.size
		}
	}
	slices.SortFunc(live, func(a, b store) int { return a.used.Compare(b.used) })
	for _, s := range live {
		if total <= maxBytes {
			break
		}
		if now.Sub(s.used) < inUseGrace {
			continue
		}
		remove(s)
		total -= s.size
	}
	return freed
}

func hold(r Request, store, flags string) func() {
	if os.MkdirAll(store, 0o750) != nil {
		return func() {}
	}
	markUsed(store, flags, r.Now())
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(inUseGrace / 4)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				markUsed(store, flags, r.Now())
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

func sweepTmp(dir string, now time.Time) {
	tmp := filepath.Join(dir, "tmp")
	ents, err := os.ReadDir(tmp)
	if err != nil {
		return
	}
	for _, e := range ents {
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > inUseGrace {
			_ = os.RemoveAll(filepath.Join(tmp, e.Name()))
		}
	}
}

func settle(r Request, name string) {
	max := r.MaxBytes
	if max <= 0 {
		max = DefaultMaxBytes
	}
	recordSize(filepath.Join(r.Cache, name))
	Evict(r.Cache, name, r.Now(), max)
}
