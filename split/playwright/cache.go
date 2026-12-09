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
	"runtime"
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

// Browsers reads, by name, the revision and version each browser the nearest installed playwright-core pins, from dir up,
// and whether that revision is installed in the browsers directory Playwright would use under environ.
func Browsers(dir string, environ []string) (map[string]string, error) {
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
	installs := browsersDir(dir, filepath.Dir(path), environ, runtime.GOOS)
	out := map[string]string{}
	for _, b := range doc.Browsers {
		if b.Name == "" {
			continue
		}
		state := "absent"
		marker := filepath.Join(installs, strings.ReplaceAll(b.Name, "-", "_")+"-"+b.Revision, "INSTALLATION_COMPLETE")
		if installs != "" {
			if _, err := os.Stat(marker); err == nil {
				state = "installed"
			}
		}
		out[b.Name] = b.Revision + " " + b.BrowserVersion + " " + state
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s names no browser", ErrInvalidInput, path)
	}
	return out, nil
}

func browsersDir(dir, core string, environ []string, goos string) string {
	get := func(k string) string {
		v := ""
		for _, kv := range environ {
			if after, ok := strings.CutPrefix(kv, k+"="); ok {
				v = after
			}
		}
		return v
	}
	home := get("HOME")
	if goos == "windows" {
		home = get("USERPROFILE")
	}
	var out string
	switch v := get("PLAYWRIGHT_BROWSERS_PATH"); {
	case v == "0":
		out = filepath.Join(core, ".local-browsers")
	case v != "":
		out = v
	case goos == "linux" && get("XDG_CACHE_HOME") != "":
		out = filepath.Join(get("XDG_CACHE_HOME"), "ms-playwright")
	case goos == "windows" && get("LOCALAPPDATA") != "":
		out = filepath.Join(get("LOCALAPPDATA"), "ms-playwright")
	case home == "":
		return ""
	case goos == "linux":
		out = filepath.Join(home, ".cache", "ms-playwright")
	case goos == "darwin":
		out = filepath.Join(home, "Library", "Caches", "ms-playwright")
	case goos == "windows":
		out = filepath.Join(home, "AppData", "Local", "ms-playwright")
	default:
		return ""
	}
	if !filepath.IsAbs(out) {
		out = filepath.Join(dir, out)
	}
	return out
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

// World digests the repository holding dir but node_modules, .git, .shinsoku, skipped outputs, dot directories outside the
// test directories and, inside them, the keyed step-relative files (specs and their imports); "" when too big to hash.
func World(dir string, roots CacheRoots, skip, keyed []string) (string, error) {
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
	inTests := func(path string) bool {
		return slices.ContainsFunc(tests, func(t string) bool { return inside(t, path) })
	}
	covered := map[string]bool{}
	for _, k := range keyed {
		covered[filepath.Join(abs, filepath.FromSlash(k))] = true
	}
	th := &treeHash{h: sha256.New(), skip: map[string]bool{}, omit: func(path string) bool {
		return covered[path] && inTests(path)
	}, dots: func(path string) bool {
		name := filepath.Base(path)
		return name != ".git" && name != stateDirName && inTests(path)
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

const stateDirName = ".shinsoku"

// VolatileEnv names the variables that change from run to run without changing a result: the shell's own, terminal
// and session ids, the host name and CI build numbers. Every variable outside it and VolatilePrefixes joins the key.
var VolatileEnv = []string{
	"PWD", "OLDPWD", "SHLVL", "_", "TERM_SESSION_ID", "WINDOWID", "TMUX", "TMUX_PANE", "STY", "SSH_AUTH_SOCK",
	"SSH_CLIENT", "SSH_CONNECTION", "SSH_TTY", "XDG_SESSION_ID", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
	"HOSTNAME", "COLUMNS", "LINES", "INVOCATION_ID", "JOURNAL_STREAM", "SYSTEMD_EXEC_PID", "WT_SESSION", "VTE_VERSION",
	"BUILD_ID", "BUILD_NUMBER", "BUILD_URL", "JOB_URL", "EXECUTOR_NUMBER",
}

// VolatilePrefixes are the CI families whose variables carry run, job and commit metadata, never a test input.
var VolatilePrefixes = []string{"GITHUB_", "RUNNER_", "ACTIONS_", "CI_", "BUILDKITE_", "CIRCLE_", "KONSOLE_"}

// EnvNames are the variables of environ that join the key: every one but VolatileEnv, VolatilePrefixes and Playwright's
// output paths. Their values only ever reach a digest.
func EnvNames(environ []string) []string {
	var out []string
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" || slices.Contains(out, k) || slices.Contains(VolatileEnv, k) || strings.Contains(k, "_OUTPUT_") {
			continue
		}
		if slices.ContainsFunc(VolatilePrefixes, func(p string) bool { return strings.HasPrefix(k, p) }) {
			continue
		}
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// EnvKey maps each variable of environ that EnvNames keeps to a digest of its value, so no value is held in a key's facts.
func EnvKey(environ []string) map[string]string {
	names := EnvNames(environ)
	out := make(map[string]string, len(names))
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if _, found := slices.BinarySearch(names, k); ok && found {
			sum := sha256.Sum256([]byte(v))
			out[k] = hex.EncodeToString(sum[:])
		}
	}
	return out
}

// Files are the test files of the plan, relative to the report's rootDir, sorted.
func (p Plan) Files() []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range p.Tests {
		if t.File != "" && !seen[t.File] {
			seen[t.File] = true
			out = append(out, t.File)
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
