// Package resultcache replays the result of a JavaScript test file whose inputs did not change: a content key per file,
// an on-disk store of passing files only, and the merge of replayed files into the tool's JSON report.
package resultcache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/versatile-sh/vtc/core/cache"
	"github.com/versatile-sh/vtc/internal/fingerprint"
)

// Tool is the test runner whose files a key, an entry or a report belongs to.
type Tool string

// The supported tools.
const (
	Jest       Tool = "jest"
	Playwright Tool = "playwright"
)

const formatVersion = 3

// ErrUncacheable wraps every reason a file gets no key or an entry is not stored; the caller then runs the file.
var ErrUncacheable = errors.New("not cacheable")

// Facts are the run-wide inputs of a key; see the field docs for what each one must cover.
type Facts struct {
	Tool Tool `json:"tool"`
	// Version is the tool's own version.
	Version string `json:"version"`
	// Config digests the config and every file it names: setup, global setup, transforms, environment, resolvers, mocks.
	Config string `json:"config"`
	// Lockfile digests the package manager's lockfile.
	Lockfile string `json:"lockfile"`
	// Runtime is the Node version and architecture (process.version and process.arch).
	Runtime string `json:"runtime"`
	// Browsers maps each Playwright browser to its version.
	Browsers map[string]string `json:"browsers"`
	// Env is EnvKey of the run's environment; it reaches the key, never an entry.
	Env map[string]string `json:"env"`
	// Args keeps run-shaping arguments (-t, --grep, --project) and drops file lists, shards, output files and reporters.
	Args []string `json:"args"`
	// StopAfter is the config's maxFailures (Playwright) or bail (Jest); a positive value refuses the cache.
	StopAfter int `json:"stopAfter"`
}

// VolatileEnv names the variables that change from run to run without changing a result: the shell's own, terminal
// and session ids, the host name, the temp folders and CI build numbers. Every other one outside VolatilePrefixes joins a key.
var VolatileEnv = []string{
	"PWD", "OLDPWD", "SHLVL", "_", "TERM_SESSION_ID", "WINDOWID", "TMUX", "TMUX_PANE", "STY", "SSH_AUTH_SOCK",
	"SSH_CLIENT", "SSH_CONNECTION", "SSH_TTY", "XDG_SESSION_ID", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
	"HOSTNAME", "COLUMNS", "LINES", "INVOCATION_ID", "JOURNAL_STREAM", "SYSTEMD_EXEC_PID", "WT_SESSION", "VTE_VERSION",
	"BUILD_ID", "BUILD_NUMBER", "BUILD_URL", "JOB_URL", "EXECUTOR_NUMBER", "TMPDIR", "TMP", "TEMP",
}

// VolatilePrefixes are the CI families whose variables carry run, job and commit metadata, never a test input.
var VolatilePrefixes = []string{"GITHUB_", "RUNNER_", "ACTIONS_", "CI_", "BUILDKITE_", "CIRCLE_", "KONSOLE_"}

// EnvNames are the variables of environ that join a key: every one but VolatileEnv, VolatilePrefixes and output paths
// (a name holding _OUTPUT_), sorted; on Windows names compare in upper case, as the OS reads them.
func EnvNames(environ []string) []string {
	return envNames(environ, runtime.GOOS)
}

func envNames(environ []string, goos string) []string {
	seen := map[string]bool{}
	var out []string
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if goos == "windows" {
			k = strings.ToUpper(k)
		}
		if !ok || k == "" || seen[k] || slices.Contains(VolatileEnv, k) || strings.Contains(k, "_OUTPUT_") ||
			slices.ContainsFunc(VolatilePrefixes, func(p string) bool { return strings.HasPrefix(k, p) }) {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// NamedEnv maps each variable that EnvNames leaves out but one of texts names to a digest of its value, so a run or commit variable a test reads
// joins its key.
func NamedEnv(environ, texts []string) map[string]string {
	kept := EnvNames(environ)
	out := map[string]string{}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" || k == "_" || slices.Contains(kept, k) || !slices.ContainsFunc(texts, func(t string) bool { return names(t, k) }) {
			continue
		}
		sum := sha256.Sum256([]byte(v))
		out[k] = hex.EncodeToString(sum[:])
	}
	return out
}

func names(text, word string) bool {
	part := func(b byte) bool {
		return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
	}
	for from := 0; ; {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(word)
		if (start == 0 || !part(text[start-1])) && (end == len(text) || !part(text[end])) {
			return true
		}
		from = end
	}
}

// EnvKey maps each variable EnvNames keeps to a digest of its value, but CI, which Bypass reads, to the value itself,
// so no other value is held in a key's facts.
func EnvKey(environ []string) map[string]string {
	return envKey(environ, runtime.GOOS)
}

func envKey(environ []string, goos string) map[string]string {
	names := envNames(environ, goos)
	out := make(map[string]string, len(names))
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if goos == "windows" {
			k = strings.ToUpper(k)
		}
		if _, found := slices.BinarySearch(names, k); !ok || !found {
			continue
		}
		if k == "CI" {
			out[k] = v
			continue
		}
		sum := sha256.Sum256([]byte(v))
		out[k] = hex.EncodeToString(sum[:])
	}
	return out
}

// Inputs are the files a test file reads: its transitive imports and any data file it opens or fixture it loads, which
// the port must add; Complete is false when the graph met an opaque or unresolved import or read, and
// Outside names the modules of Node and the packages they take.
type Inputs struct {
	Files    []string
	Complete bool
	Outside  []string
}

// Bypass names why runs with these facts must never use the cache (snapshot writes, coverage, watch, retries, a stop
// after failures), or is empty.
func Bypass(f Facts) string {
	if f.StopAfter > 0 {
		return "the run stops after failures, so files it never reached look skipped"
	}
	switch f.Tool {
	case Jest:
		return jestBypass(f.Args, f.Env)
	case Playwright:
		return playwrightBypass(f.Args)
	}
	return fmt.Sprintf("unknown tool %q", f.Tool)
}

type flag struct {
	name, value string
	valued      bool
}

func flags(args []string, takesValue map[string]bool) []flag {
	var out []flag
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name, value, valued := strings.Cut(a, "=")
		if !valued && takesValue[name] && i+1 < len(args) {
			i++
			value, valued = args[i], true
		}
		out = append(out, flag{name, value, valued})
	}
	return out
}

func falsy(v string) bool { return v == "false" || v == "0" }

func jestBypass(args []string, env map[string]string) string {
	ci := env["CI"] != "" && !falsy(env["CI"])
	for _, f := range flags(args, nil) {
		switch f.name {
		case "-u", "--updateSnapshot", "--update-snapshot":
			return "the run writes snapshots"
		case "--coverage", "--collectCoverage", "--collect-coverage":
			if !f.valued || !falsy(f.value) {
				return "the run collects coverage"
			}
		case "--watch", "--watchAll", "--watch-all":
			return "the run watches"
		case "--listTests", "--list-tests", "--showConfig", "--show-config":
			return "the run lists instead of testing"
		case "--bail", "-b":
			if !f.valued || !falsy(f.value) {
				return "the run stops after failures"
			}
		case "--no-ci":
			ci = false
		case "--ci":
			ci = !f.valued || !falsy(f.value)
		default:
			if reason := jestShort(f.name); reason != "" {
				return reason
			}
		}
	}
	if !ci {
		return "the run is not in CI mode, so Jest may write new snapshots"
	}
	return ""
}

var jestShortRefused = map[rune]string{'u': "the run writes snapshots", 'b': "the run stops after failures"}

func jestShort(name string) string {
	if strings.HasPrefix(name, "--") || !strings.HasPrefix(name, "-") {
		return ""
	}
	for _, r := range name[1:] {
		if reason, ok := jestShortRefused[r]; ok {
			return reason
		}
	}
	return ""
}

func playwrightBypass(args []string) string {
	valued := map[string]bool{"--retries": true, "--repeat-each": true, "--update-snapshots": true, "--max-failures": true}
	for _, f := range flags(args, valued) {
		switch f.name {
		case "-x":
			return "the run stops after the first failure"
		case "--max-failures":
			if f.value != "0" {
				return "the run stops after failures"
			}
		case "-u", "--update-snapshots", "--update-source-method":
			if f.name != "--update-snapshots" || f.value != "none" {
				return "the run writes snapshots"
			}
		case "--retries":
			if f.value != "0" {
				return "the run retries"
			}
		case "--repeat-each":
			if f.value != "1" {
				return "the run repeats tests"
			}
		case "--last-failed", "--only-changed":
			return "the run selects by history"
		case "--ui", "--debug", "--list":
			return "the run is interactive or lists instead of testing"
		}
	}
	return ""
}

// Keyer makes the keys of one run: it checks the facts once and digests each file at most once.
type Keyer struct {
	tree  fingerprint.Tree
	tool  Tool
	facts string

	mu      sync.Mutex
	digests map[string]digest
}

type digest struct {
	file cache.File
	err  error
}

// NewKeyer checks the facts of a run under root; it fails with ErrUncacheable when a fact is missing or Bypass objects.
func NewKeyer(root string, f Facts) (*Keyer, error) {
	if reason := Bypass(f); reason != "" {
		return nil, fmt.Errorf("%w: %s", ErrUncacheable, reason)
	}
	if f.Version == "" || f.Config == "" || f.Lockfile == "" || f.Runtime == "" {
		return nil, fmt.Errorf("%w: the tool version, config, lockfile and runtime are all needed", ErrUncacheable)
	}
	if f.Tool == Playwright && len(f.Browsers) == 0 {
		return nil, fmt.Errorf("%w: the browser versions are needed", ErrUncacheable)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	data, err := json.Marshal(struct {
		Facts
		OS   string `json:"os"`
		Arch string `json:"arch"`
	}{f, runtime.GOOS, runtime.GOARCH})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	return &Keyer{tree: fingerprint.Tree{Root: abs}, tool: f.Tool, facts: cache.Digest(data), digests: map[string]digest{}}, nil
}

// Key is the hex SHA-256 of the facts and the content of file, its inputs and its default-location snapshots, by relative
// path; concurrent-safe. Incomplete inputs or a file missing, unreadable or outside the root fail with ErrUncacheable.
func (k *Keyer) Key(file string, in Inputs) (string, error) {
	if !in.Complete {
		return "", fmt.Errorf("%w: the imports of %s are not fully resolved", ErrUncacheable, file)
	}
	self, err := k.digest(file)
	if err != nil {
		return "", err
	}
	snapshots, err := k.snapshots(self.Path)
	if err != nil {
		return "", err
	}
	inputs := make([]cache.File, 0, len(in.Files)+len(snapshots))
	for _, p := range slices.Concat(in.Files, snapshots) {
		d, err := k.digest(p)
		if err != nil {
			return "", err
		}
		if d.Path != self.Path {
			inputs = append(inputs, d)
		}
	}
	slices.SortFunc(inputs, func(a, b cache.File) int { return strings.Compare(a.Path, b.Path) })
	inputs = slices.CompactFunc(inputs, func(a, b cache.File) bool { return a.Path == b.Path })
	data, err := json.Marshal(struct {
		Version int          `json:"version"`
		Facts   string       `json:"facts"`
		File    cache.File   `json:"file"`
		Inputs  []cache.File `json:"inputs"`
	}{formatVersion, k.facts, self, inputs})
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	return cache.Digest(data), nil
}

func (k *Keyer) digest(p string) (cache.File, error) {
	rel, err := relative(k.tree.Root, p)
	if err != nil {
		return cache.File{}, err
	}
	k.mu.Lock()
	d, ok := k.digests[rel]
	k.mu.Unlock()
	if ok {
		return d.file, d.err
	}
	f, err := k.tree.File(rel)
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	k.mu.Lock()
	k.digests[rel] = digest{f, err}
	k.mu.Unlock()
	return f, err
}

func (k *Keyer) snapshots(rel string) ([]string, error) {
	switch k.tool {
	case Jest:
		snap := path.Join(path.Dir(rel), "__snapshots__", path.Base(rel)+".snap")
		if _, err := os.Lstat(filepath.Join(k.tree.Root, filepath.FromSlash(snap))); err != nil {
			if errors.Is(err, iofs.ErrNotExist) {
				return nil, nil
			}
			return nil, fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		return []string{snap}, nil
	case Playwright:
		dir := rel + "-snapshots"
		var out []string
		err := iofs.WalkDir(os.DirFS(k.tree.Root), dir, func(p string, d iofs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				out = append(out, p)
			}
			return nil
		})
		if err != nil && !errors.Is(err, iofs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		return out, nil
	}
	return nil, nil
}

func throughLinks(root, p, rel string) string {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return rel
	}
	realP, err := filepath.EvalSymlinks(p)
	if err != nil {
		realP = p
	}
	if r, err := filepath.Rel(realRoot, realP); err == nil && filepath.IsLocal(r) {
		return r
	}
	return rel
}

func relative(root, p string) (string, error) {
	rel := filepath.Clean(p)
	if filepath.IsAbs(rel) {
		r, err := filepath.Rel(root, rel)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		if !filepath.IsLocal(r) {
			r = throughLinks(root, rel, r)
		}
		rel = r
	}
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%w: %s is outside the project", ErrUncacheable, p)
	}
	return filepath.ToSlash(rel), nil
}
