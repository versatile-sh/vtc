package playwright

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// CacheRoots are what a shard needs to key the result cache, relative to the step directory: the report's rootDir, every test
// directory, the config and global setup files every test depends on, whether a project depends on another and the config's maxFailures.
type CacheRoots struct {
	Root      string   `json:"root"`
	TestDirs  []string `json:"test_dirs"`
	Global    []string `json:"global,omitempty"`
	Dependent bool     `json:"dependent,omitempty"`
	StopAfter int      `json:"stop_after,omitempty"`
}

// CacheRootsOf reads the cache roots of a listing made in dir; it returns nil when the listing names no rootDir, test directory or config.
func CacheRootsOf(dir string, l Listing) *CacheRoots {
	root, ok := relativeTo(dir, l.Root)
	if l.Root == "" || !ok || len(l.reach.testDirs) == 0 || l.reach.config == "" {
		return nil
	}
	c := &CacheRoots{Root: root, Dependent: len(l.reach.needed) > 0, StopAfter: l.stopAfter}
	for _, g := range append([]string{l.reach.config}, l.reach.setup...) {
		rel, ok := relativeTo(dir, g)
		if !ok {
			return nil
		}
		c.Global = append(c.Global, rel)
	}
	for _, d := range l.reach.testDirs {
		rel, ok := relativeTo(dir, d)
		if d == "" || !ok {
			return nil
		}
		if !slices.Contains(c.TestDirs, rel) {
			c.TestDirs = append(c.TestDirs, rel)
		}
	}
	slices.Sort(c.TestDirs)
	return c
}

// Whole returns the planned test count of each file that shard (from 0) runs completely, across projects.
// It returns none for Playwright's own shards and for a plan with shared projects, whose results a replay cannot stand for.
func (p Plan) Whole(shard int) map[string]int {
	if p.Mode == ModeShard || shard < 0 || shard >= len(p.Shards) || len(p.sharedIDs()) > 0 {
		return nil
	}
	total := map[string]int{}
	file := make(map[string]string, len(p.Tests))
	for _, t := range p.Tests {
		total[t.File]++
		file[t.ID] = t.File
	}
	here := map[string]int{}
	for _, id := range p.Shards[shard].IDs {
		here[file[id]]++
	}
	out := map[string]int{}
	for f, n := range here {
		if f != "" && n == total[f] {
			out[f] = n
		}
	}
	return out
}

// Without returns the plan with shard (from 0) left without the tests of files; the other shards and the listing stay as they are.
func (p Plan) Without(shard int, files map[string]bool) Plan {
	if shard < 0 || shard >= len(p.Shards) || len(files) == 0 {
		return p
	}
	file := make(map[string]string, len(p.Tests))
	for _, t := range p.Tests {
		file[t.ID] = t.File
	}
	p.Shards = slices.Clone(p.Shards)
	s := p.Shards[shard]
	var ids, lines []string
	for i, id := range s.IDs {
		if files[file[id]] {
			continue
		}
		ids = append(ids, id)
		if i < len(s.Lines) {
			lines = append(lines, s.Lines[i])
		}
	}
	s.IDs, s.Lines = ids, lines
	p.Shards[shard] = s
	return p
}

// FragmentTests counts the tests of one file's report fragment, across projects, and sums the time their results took.
func FragmentTests(fragment json.RawMessage) (int, time.Duration, error) {
	var s jsonSuite
	if err := json.Unmarshal(fragment, &s); err != nil {
		return 0, 0, fmt.Errorf("%w: report fragment: %w", ErrInvalidInput, err)
	}
	n, ms := 0, 0.0
	var visit func(jsonSuite)
	visit = func(s jsonSuite) {
		for _, sp := range s.Specs {
			n += len(sp.Tests)
			for _, t := range sp.Tests {
				for _, r := range t.Results {
					ms += r.Duration
				}
			}
		}
		for _, c := range s.Suites {
			visit(c)
		}
	}
	visit(s)
	return n, time.Duration(ms * float64(time.Millisecond)), nil
}

// Runtime returns the Node version and architecture in dir (process.version and process.arch), the runtime a cached result was made with.
func (t *Tests) Runtime(ctx context.Context, dir string) (string, error) {
	out, err := t.run.Run(ctx, dir, "node", "-p", "process.version + ' ' + process.arch")
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", fmt.Errorf("%w: node printed no version", ErrInvalidInput)
	}
	return v, nil
}

// Browsers reads, by name, the revision and version of each browser the nearest installed playwright-core pins, from dir up.
func Browsers(dir string) (map[string]string, error) {
	path, err := upward(dir, filepath.Join("node_modules", "playwright-core", "browsers.json"))
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	var doc struct {
		Browsers []struct {
			Name           string `json:"name"`
			Revision       string `json:"revision"`
			BrowserVersion string `json:"browserVersion"`
		} `json:"browsers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidInput, path, err)
	}
	out := map[string]string{}
	for _, b := range doc.Browsers {
		if b.Name != "" {
			out[b.Name] = b.Revision + " " + b.BrowserVersion
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s names no browser", ErrInvalidInput, path)
	}
	return out, nil
}

var lockfiles = []string{"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb"}

// Lockfile digests the nearest package manager lockfile from dir up, by name and content; it returns "" when there is none.
func Lockfile(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := abs; ; d = filepath.Dir(d) {
		for _, name := range lockfiles {
			raw, err := os.ReadFile(filepath.Clean(filepath.Join(d, name)))
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			sum := sha256.Sum256(append([]byte(name+"\n"), raw...))
			return hex.EncodeToString(sum[:]), nil
		}
		if filepath.Dir(d) == d {
			return "", nil
		}
	}
}

// World digests every file of the repository holding dir that no import graph of a spec sees: all but node_modules, dot and
// skipped output directories and the scripts inside the test directories other than the Global ones; "" when too big to hash.
func World(dir string, roots CacheRoots, skip []string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	top := abs
	for d := abs; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			top = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	var tests []string
	for _, t := range roots.TestDirs {
		tests = append(tests, filepath.Join(abs, filepath.FromSlash(t)))
	}
	global := map[string]bool{}
	for _, g := range roots.Global {
		global[filepath.Join(abs, filepath.FromSlash(g))] = true
	}
	th := &treeHash{h: sha256.New(), skip: map[string]bool{}, omit: func(path string) bool {
		return !global[path] && slices.Contains(scriptExts, strings.ToLower(filepath.Ext(path))) && slices.ContainsFunc(tests, func(t string) bool { return inside(t, path) })
	}}
	for _, s := range skip {
		th.skip[filepath.Clean(filepath.Join(abs, filepath.FromSlash(s)))] = true
	}
	if err := th.walk(top); err != nil {
		if errors.Is(err, errTreeTooBig) {
			return "", nil
		}
		return "", err
	}
	return hex.EncodeToString(th.h.Sum(nil)), nil
}

// EnvNames are the variables of environ, besides resultcache.EnvAllowlist, that may change a Playwright result:
// BASE_URL and every PLAYWRIGHT_ or PW_ one except the output paths. Their values only ever reach a digest.
func EnvNames(environ []string) []string {
	out := []string{"BASE_URL"}
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if ok && (strings.HasPrefix(k, "PLAYWRIGHT_") || strings.HasPrefix(k, "PW_")) && !strings.Contains(k, "_OUTPUT_") && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func upward(dir, rel string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := abs; ; d = filepath.Dir(d) {
		p := filepath.Join(d, rel)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("%w: no %s from %s up", ErrInvalidInput, filepath.ToSlash(rel), dir)
		}
	}
}
