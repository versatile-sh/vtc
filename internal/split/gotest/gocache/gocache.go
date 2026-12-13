// Package gocache reads go test's result cache as cmd/go reads it, so a step can prove without starting go that go
// test would replay the passing result of each package; any doubt is a miss, never a hit.
package gocache

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type id [sha256.Size]byte

const (
	hexSize   = 2 * sha256.Size
	entrySize = 2 + 1 + hexSize + 1 + hexSize + 1 + 20 + 1 + 20 + 1
)

// ErrUncacheable says an argument of the run, such as -count=1, keeps go test from caching it, so no test log exists.
var ErrUncacheable = errors.New("an argument makes the run uncacheable")

var (
	testlogMagic = []byte("# test log\n")
	errNoLog     = errors.New("go test's cache holds no list of what its last run read")
	errNoResult  = errors.New("go test's cache holds no result for what the tests read now")
	errExpired   = errors.New("go clean -testcache expired the cached result")
	errNotPassed = errors.New("the cached result is not a pass")
)

// Cache is a go build cache directory as the go command of one version reads it.
type Cache struct {
	dir    string
	salt   string
	expire time.Time
}

// Open returns the cache in dir for the go command whose runtime.Version is goVersion, with the expiry go clean
// -testcache wrote; it fails for the "off" cache or a directory it cannot read.
func Open(dir, goVersion string) (Cache, error) {
	if dir == "" || dir == "off" || !filepath.IsAbs(dir) {
		return Cache{}, fmt.Errorf("the go build cache %q cannot be read", dir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return Cache{}, fmt.Errorf("the go build cache %q cannot be read", dir)
	}
	c := Cache{dir: dir, salt: stripExperiment(goVersion)}
	if data, _ := os.ReadFile(filepath.Clean(filepath.Join(dir, "testexpire.txt"))); len(data) > 0 && data[len(data)-1] == '\n' {
		if t, err := strconv.ParseInt(string(data[:len(data)-1]), 10, 64); err == nil {
			c.expire = time.Unix(0, t)
		}
	}
	return c, nil
}

func stripExperiment(version string) string {
	if i := strings.Index(version, " X:"); i >= 0 {
		return version[:i]
	}
	if i := strings.Index(version, "-X:"); i >= 0 {
		return version[:i]
	}
	return version
}

func (c Cache) newHash() hash.Hash {
	h := sha256.New()
	h.Write([]byte(c.salt))
	return h
}

func sum(h hash.Hash) id {
	var out id
	h.Sum(out[:0])
	return out
}

func subkey(parent id, desc string) id {
	h := sha256.New()
	h.Write([]byte("subkey:"))
	h.Write(parent[:])
	h.Write([]byte(desc))
	return sum(h)
}

func (c Cache) fileName(k id, kind string) string {
	return filepath.Join(c.dir, fmt.Sprintf("%02x", k[0]), fmt.Sprintf("%x", k)+"-"+kind)
}

func (c Cache) entry(k id) (id, int64, time.Time, bool) {
	data, err := os.ReadFile(c.fileName(k, "a"))
	if err != nil || len(data) != entrySize {
		return id{}, 0, time.Time{}, false
	}
	if data[0] != 'v' || data[1] != '1' || data[2] != ' ' || data[3+hexSize] != ' ' || data[3+hexSize+1+hexSize] != ' ' ||
		data[3+hexSize+1+hexSize+1+20] != ' ' || data[entrySize-1] != '\n' {
		return id{}, 0, time.Time{}, false
	}
	var got, out id
	if _, err := hex.Decode(got[:], data[3:3+hexSize]); err != nil || got != k {
		return id{}, 0, time.Time{}, false
	}
	if _, err := hex.Decode(out[:], data[3+hexSize+1:3+hexSize+1+hexSize]); err != nil {
		return id{}, 0, time.Time{}, false
	}
	rest := data[3+hexSize+1+hexSize+1:]
	size, err := strconv.ParseInt(strings.TrimLeft(string(rest[:20]), " "), 10, 64)
	if err != nil || size < 0 {
		return id{}, 0, time.Time{}, false
	}
	nanos, err := strconv.ParseInt(strings.TrimLeft(string(rest[21:41]), " "), 10, 64)
	if err != nil || nanos < 0 {
		return id{}, 0, time.Time{}, false
	}
	return out, size, time.Unix(0, nanos), true
}

func (c Cache) bytes(k id) ([]byte, time.Time, bool) {
	out, _, at, ok := c.entry(k)
	if !ok {
		return nil, time.Time{}, false
	}
	data, _ := os.ReadFile(c.fileName(out, "d"))
	if sha256.Sum256(data) != out {
		return nil, time.Time{}, false
	}
	return data, at, true
}

// Package is one package a go test call ran: its directory, the module, GOPATH or GOROOT tree go list reports as its
// Root, and the action ID of the link of its test binary.
type Package struct {
	Dir    string
	Root   string
	LinkID string
}

// Env is the environment the go command of the call sees; a variable named in Volatile differs on every call, so a test
// that reads it never replays.
type Env struct {
	Lookup   func(name string) (string, bool)
	Volatile []string
}

func (c Cache) testID(linkID string, cacheArgs []string) id {
	h := c.newHash()
	fmt.Fprintf(h, "test binary %s args %q execcmd %q", linkID, cacheArgs, []string(nil))
	return sum(h)
}

// Reads returns the sorted names of the environment variables the cached last run of p's test binary read, GODEBUG
// included; it fails when the cache holds no list of what that run read.
func (c Cache) Reads(p Package, args []string) ([]string, error) {
	cacheArgs, ok := CacheArgs(args)
	if !ok {
		return nil, ErrUncacheable
	}
	if p.LinkID == "" {
		return nil, errNoLog
	}
	log, _, ok := c.bytes(c.testID(p.LinkID, cacheArgs))
	if !ok || !bytes.HasPrefix(log, testlogMagic) || log[len(log)-1] != '\n' {
		return nil, errNoLog
	}
	names := map[string]bool{"GODEBUG": true}
	for _, line := range bytes.Split(bytes.TrimPrefix(log, testlogMagic), []byte("\n")) {
		if op, name, found := strings.Cut(string(line), " "); found && op == "getenv" {
			names[name] = true
		}
	}
	return slices.Sorted(maps.Keys(names)), nil
}

// Replays returns nil when go test, run now with env and the test binary arguments args, would print the cached pass of
// p; otherwise why not. It mirrors cmd/go's runCache.tryCacheWithID and computeTestInputsID.
func (c Cache) Replays(p Package, args []string, env Env, now time.Time) error {
	cacheArgs, ok := CacheArgs(args)
	if !ok {
		return errors.New("an argument makes the run uncacheable")
	}
	if p.Root == "" || p.LinkID == "" {
		return errNoLog
	}
	testID := c.testID(p.LinkID, cacheArgs)
	log, _, ok := c.bytes(testID)
	if !ok || !bytes.HasPrefix(log, testlogMagic) || log[len(log)-1] != '\n' {
		return errNoLog
	}
	inputs, err := c.inputsID(log, p, env, now)
	if err != nil {
		return err
	}
	out, at, ok := c.bytes(subkey(testID, fmt.Sprintf("inputs:%x", inputs)))
	if !ok || len(out) == 0 || out[len(out)-1] != '\n' {
		return errNoResult
	}
	if at.Before(c.expire) {
		return errExpired
	}
	i := bytes.LastIndexByte(out[:len(out)-1], '\n') + 1
	if !bytes.HasPrefix(out[i:], []byte("ok  \t")) || bytes.IndexByte(out[i+len("ok  \t"):], '\t') < 0 {
		return errNotPassed
	}
	return nil
}
