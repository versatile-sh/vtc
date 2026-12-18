// Package gitrepo reads the head commit, the dirty flag, the content hash and the changed files of a working tree through the git command line.
package gitrepo

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

// Repo implements port.Repo with the git found on PATH; with Now set, a hash made by one call spares later calls, and
// later runs when Cache names a folder, from re-reading files whose stat is unchanged and not modified within 2 s of it.
type Repo struct {
	Now     port.Clock
	Environ []string
	Cache   string
	Omit    []string
}

type snapshot struct {
	native *nativeState
	head   string
}

func (p *prefetched) lstat(path, full string) (os.FileInfo, error) {
	if p != nil && p.native != nil {
		if k, ok := p.native.known[path]; ok && k.info != nil {
			return k.info, nil
		}
	}
	return os.Lstat(full)
}

func (p *prefetched) knownSHA(path string, f format, fi os.FileInfo) []byte {
	if p == nil || p.native == nil {
		return nil
	}
	k, ok := p.native.known[path]
	if !ok {
		return nil
	}
	if at, seen := stampOf(f.name, fi); !seen || at != k.at {
		return nil
	}
	return k.sha
}

func (l listing) skips(p, prefix string) bool {
	if skippedState(p, prefix) {
		return true
	}
	rel, ok := strings.CutPrefix(p, prefix)
	if !ok {
		return false
	}
	return slices.ContainsFunc(l.omit, func(o string) bool { return rel == o || strings.HasPrefix(rel, o+"/") })
}

func skippedState(p, prefix string) bool {
	state := prefix + ".vtc"
	return p == state || strings.HasPrefix(p, state+"/")
}

func (r Repo) inProcess(dir string) (snapshot, error) {
	if r.Now == nil || r.Environ == nil {
		return snapshot{}, fallback("no clock or environment")
	}
	return nativeOmitting(dir, r.Now(), r.Environ, r.Cache, r.Omit)
}

func (r Repo) headNative(ctx context.Context, dir string, snap snapshot, collect bool) (schema.Git, map[string]string, error) {
	n := snap.native
	out := schema.Git{Head: snap.head, Dirty: n.list.dirty}
	pre := prefetched{head: snap.head, top: n.top, prefix: n.prefix, f: n.f, paths: n.paths, gitlinks: map[string]string{}, native: n}
	var files map[string]string
	if collect {
		files = map[string]string{}
	}
	hash, err := tree(ctx, dir, 0, n.list, r.now(), files, &pre)
	if err != nil {
		out.TreeError = err.Error()
		collect, files = false, nil
	} else {
		out.Tree = hash
	}
	if collect {
		if err := n.ignoredFiles(files); err != nil {
			return schema.Git{}, nil, err
		}
	}
	return out, files, nil
}

func (n *nativeState) ignoredFiles(files map[string]string) error {
	name := relativeTo(n.top, n.prefix)
	add := func(p string, d fs.DirEntry) error {
		if d != nil && !d.Type().IsRegular() && d.Type()&fs.ModeSymlink == 0 {
			return fallback("%s is a special file", p)
		}
		key := name(p)
		if _, seen := files[key]; seen {
			return nil
		}
		if fi, err := os.Lstat(filepath.Join(n.top, filepath.FromSlash(p))); err == nil {
			files[key] = ignoredDigest(fi)
		}
		return nil
	}
	for _, p := range n.list.ignored {
		folder, isFolder := strings.CutSuffix(p, "/")
		if !isFolder {
			if err := add(p, nil); err != nil {
				return err
			}
			continue
		}
		err := filepath.WalkDir(filepath.Join(n.top, filepath.FromSlash(folder)), func(full string, d fs.DirEntry, err error) error {
			if err != nil {
				return fallback("the ignored folder %s cannot be read", folder)
			}
			if d.Name() == ".git" {
				return fallback("%s holds a nested repository", folder)
			}
			if d.IsDir() {
				return nil
			}
			return add(repoPath(n.top, full), d)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func ignoredDigest(fi fs.FileInfo) string {
	return fmt.Sprintf("ignored %o %d %d", fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
}

const ignoreState = ":(exclude).vtc"

func (r Repo) excludes() []string {
	out := []string{ignoreState}
	for _, o := range r.Omit {
		out = append(out, ":(exclude)"+o)
	}
	return out
}

// Head returns the short head commit ("" before the first commit), whether the tree has changes (.vtc never counts)
// and the content hash of the tree, outside symlink targets included ("" when it cannot be made); ok is false outside git.
func (r Repo) Head(ctx context.Context, dir string) (schema.Git, bool) {
	git, _, ok := r.head(ctx, dir, false)
	return git, ok
}

// Snapshot is Head with the digest of every file its tree hash reads, by path relative to dir ("../" above it), from the
// same walk, plus every other file git ignores by its mode, size and modification time; nil when either cannot be read.
func (r Repo) Snapshot(ctx context.Context, dir string) (schema.Git, map[string]string, bool) {
	return r.head(ctx, dir, true)
}

func (r Repo) head(ctx context.Context, dir string, collect bool) (schema.Git, map[string]string, bool) {
	if !collect || len(r.Omit) == 0 {
		if snap, err := r.inProcess(dir); err == nil {
			if git, files, err := r.headNative(ctx, dir, snap, collect); err == nil {
				return git, files, true
			}
		}
	}
	if pre, ok := probe(ctx, dir); ok {
		return r.headFast(ctx, dir, collect, pre)
	}
	if !r.IsRepo(ctx, dir) {
		return schema.Git{}, nil, false
	}
	var out schema.Git
	if head, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--short", "HEAD")); err == nil {
		out.Head = strings.TrimSpace(string(head))
	}
	st, err := status(ctx, dir, r.excludes()...)
	st.omit = r.Omit
	out.Dirty = err != nil || st.dirty
	if err != nil {
		out.TreeError = err.Error()
		return out, nil, true
	}
	var files map[string]string
	if collect {
		files = map[string]string{}
	}
	hash, err := tree(ctx, dir, 0, st, r.now(), files, nil)
	if err != nil {
		out.TreeError = err.Error()
		return out, nil, true
	}
	out.Tree = hash
	if collect && ignoredFiles(ctx, dir, files, nil) != nil {
		files = nil
	}
	return out, files, true
}

type prefetched struct {
	head      string
	top       string
	prefix    string
	f         format
	paths     []string
	gitlinks  map[string]string
	listedErr error
	native    *nativeState
}

func probe(ctx context.Context, dir string) (prefetched, bool) {
	out, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree", "--path-format=absolute", "--show-toplevel", "--show-object-format", "--show-prefix", "--short", "HEAD"))
	if err != nil {
		return prefetched{}, false
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) != 5 || lines[0] != "true" {
		return prefetched{}, false
	}
	f, ok := formats[lines[2]]
	if !ok {
		return prefetched{}, false
	}
	return prefetched{head: lines[4], top: lines[1], prefix: lines[3], f: f}, true
}

func sparse(ctx context.Context, dir string) bool {
	out, _ := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "config", "--bool", "core.sparseCheckout"))
	return strings.TrimSpace(string(out)) == "true"
}

func (r Repo) headFast(ctx context.Context, dir string, collect bool, pre prefetched) (schema.Git, map[string]string, bool) {
	out := schema.Git{Head: pre.head}
	sparseCh := make(chan bool, 1)
	go func() { sparseCh <- sparse(ctx, dir) }()
	listedCh := make(chan prefetched, 1)
	go func() {
		l := pre
		l.paths, l.gitlinks, l.listedErr = listed(ctx, pre.top)
		listedCh <- l
	}()
	st, err := status(ctx, dir, r.excludes()...)
	st.omit = r.Omit
	isSparse, withList := <-sparseCh, <-listedCh
	out.Dirty = err != nil || st.dirty
	if err != nil {
		out.TreeError = err.Error()
		return out, nil, true
	}
	if isSparse {
		out.TreeError = fmt.Sprintf("%s is a sparse checkout, whose files outside the cone are not on disk, so its tree cannot be proved", pre.top)
		return out, nil, true
	}
	var files map[string]string
	if collect {
		files = map[string]string{}
	}
	hash, err := tree(ctx, dir, 0, st, r.now(), files, &withList)
	if err != nil {
		out.TreeError = err.Error()
		return out, nil, true
	}
	out.Tree = hash
	if collect && ignoredFiles(ctx, dir, files, &withList) != nil {
		files = nil
	}
	return out, files, true
}

func ignoredFiles(ctx context.Context, dir string, files map[string]string, pre *prefetched) error {
	var top, prefix string
	if pre != nil {
		top, prefix = pre.top, pre.prefix
	} else {
		var err error
		if top, prefix, _, err = layout(ctx, dir); err != nil {
			return err
		}
	}
	out, err := trace.Output(ctx, neutralGit(ctx, top, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--full-name", "--", ":/"))
	if err != nil {
		return fmt.Errorf("git ls-files --ignored: %w", err)
	}
	name := relativeTo(top, prefix)
	state := prefix + ".vtc"
	for p := range strings.SplitSeq(string(out), "\x00") {
		p = strings.TrimSuffix(p, "/")
		if p == "" || p == state || strings.HasPrefix(p, state+"/") {
			continue
		}
		key := name(p)
		if _, seen := files[key]; seen {
			continue
		}
		fi, err := os.Lstat(filepath.Join(top, filepath.FromSlash(p)))
		if err != nil {
			continue
		}
		files[key] = ignoredDigest(fi)
	}
	return nil
}

const nestedDepth = 8

var neutral = []string{
	"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.autocrlf=false",
	"-c", "core.safecrlf=false", "-c", "core.symlinks=true", "-c", "core.fileMode=true", "-c", "core.ignorecase=false",
	"-c", "gc.auto=0", "-c", "maintenance.auto=false",
}

func neutralGit(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "git", slices.Concat([]string{"--no-optional-locks", "-C", dir}, neutral, args)...)
}

type listing struct {
	omit      []string
	dirty     bool
	untracked []string
	ignored   []string
}

func status(ctx context.Context, dir string, exclude ...string) (listing, error) {
	args := append([]string{"status", "--porcelain=v2", "-z", "--untracked-files=all", "--ignored=matching", "--no-renames", "--", ":/"}, exclude...)
	out, err := trace.Output(ctx, neutralGit(ctx, dir, args...))
	if err != nil {
		return listing{}, fmt.Errorf("git status: %w", err)
	}
	var l listing
	for rec := range strings.SplitSeq(string(out), "\x00") {
		switch {
		case rec == "":
		case strings.HasPrefix(rec, "! "):
			l.ignored = append(l.ignored, rec[2:])
		case strings.HasPrefix(rec, "? "):
			l.dirty = true
			l.untracked = append(l.untracked, strings.TrimSuffix(rec[2:], "/"))
		default:
			l.dirty = true
		}
	}
	return l, nil
}

func goInput(p string) bool {
	if strings.HasSuffix(p, "/") {
		return false
	}
	base := path.Base(p)
	return strings.HasSuffix(base, ".go") || base == "go.mod" || base == "go.sum" || base == "go.work" || base == "go.work.sum"
}

type entry struct {
	mode string
	path string
	sha  []byte
	file string
	link bool
	at   stamp
	seen bool
}

type format struct {
	name string
	new  func() hash.Hash
	size int
}

var formats = map[string]format{
	"sha1":   {"sha1", sha1.New, sha1.Size},
	"sha256": {"sha256", sha256.New, sha256.Size},
}

func (r Repo) now() time.Time {
	if r.Now == nil {
		return time.Time{}
	}
	return r.Now()
}

// OutsideLinks and NestedPrefix name the Snapshot entries of the symlinks that leave the repository and of each nested
// repository; both start above the project on purpose, so a change to them maps to no package.
const (
	OutsideLinks = "../(symlinks leaving the repository)"
	NestedPrefix = "../(nested repository) "
)

func tree(ctx context.Context, dir string, depth int, st listing, since time.Time, files map[string]string, pre *prefetched) (string, error) {
	if depth > nestedDepth {
		return "", fmt.Errorf("repositories nested deeper than %d", nestedDepth)
	}
	var top, prefix string
	var f format
	var err error
	if pre != nil {
		top, prefix, f = pre.top, pre.prefix, pre.f
	} else if top, prefix, f, err = layout(ctx, dir); err != nil {
		return "", err
	}
	entries, ignored, nested, links, err := walk(ctx, top, prefix, f, st, pre)
	if err != nil {
		return "", err
	}
	all := slices.Concat(entries, ignored)
	if err := hashFiles(ctx, f, all, since); err != nil {
		return "", err
	}
	entries, ignored = all[:len(entries)], all[len(entries):]
	root := hex.EncodeToString(writeTree(f, entries))
	name := relativeTo(top, prefix)
	if files != nil {
		for _, e := range all {
			files[name(e.path)] = fmt.Sprintf("%s %x", e.mode, e.sha)
		}
	}
	for _, e := range ignored {
		links = append(links, fmt.Sprintf("ignored %s %x %s", e.mode, e.sha, e.path))
	}
	if len(nested) == 0 && len(links) == 0 {
		return root, nil
	}
	sum := sha256.New()
	field(sum, root)
	for _, p := range nested {
		hash, err := nestedTree(ctx, p, depth, since)
		if err != nil {
			return "", err
		}
		field(sum, "nested "+hash+" "+p)
		if files != nil {
			files[NestedPrefix+name(repoPath(top, p))] = hash
		}
	}
	outside := sha256.New()
	for _, line := range links {
		field(sum, line)
		field(outside, line)
	}
	if files != nil && len(links) > len(ignored) {
		files[OutsideLinks] = hex.EncodeToString(outside.Sum(nil))
	}
	return "nested-" + hex.EncodeToString(sum.Sum(nil)), nil
}

func relativeTo(top, prefix string) func(string) string {
	base := filepath.Join(top, filepath.FromSlash(prefix))
	return func(p string) string {
		if prefix == "" {
			return p
		}
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			return rest
		}
		rel, err := filepath.Rel(base, filepath.Join(top, filepath.FromSlash(p)))
		if err != nil {
			return "../" + p
		}
		return filepath.ToSlash(rel)
	}
}

func repoPath(top, full string) string {
	rel, err := filepath.Rel(top, full)
	if err != nil {
		return full
	}
	return filepath.ToSlash(rel)
}

func field(w io.Writer, s string) {
	fmt.Fprintf(w, "%d:%s", len(s), s)
}

func layout(ctx context.Context, dir string) (top, prefix string, f format, err error) {
	out, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--show-object-format", "--show-prefix"))
	if err != nil {
		return "", "", format{}, fmt.Errorf("git rev-parse: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) < 2 {
		return "", "", format{}, fmt.Errorf("git rev-parse printed %q", out)
	}
	f, ok := formats[lines[1]]
	if !ok {
		return "", "", format{}, fmt.Errorf("the object format %q is not one vtc can hash", lines[1])
	}
	if len(lines) > 2 {
		prefix = lines[2]
	}
	sparse, _ := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "config", "--bool", "core.sparseCheckout"))
	if strings.TrimSpace(string(sparse)) == "true" {
		return "", "", format{}, fmt.Errorf("%s is a sparse checkout, whose files outside the cone are not on disk, so its tree cannot be proved", lines[0])
	}
	return lines[0], prefix, f, nil
}

func walk(ctx context.Context, top, prefix string, f format, st listing, pre *prefetched) (entries, ignored []entry, nested, links []string, err error) {
	var paths []string
	var gitlinks map[string]string
	if pre != nil {
		paths, gitlinks, err = pre.paths, pre.gitlinks, pre.listedErr
	} else {
		paths, gitlinks, err = listed(ctx, top)
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}
	leaves := map[string]bool{}
	for _, p := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(paths, st.untracked)))) {
		if st.skips(p, prefix) || under(leaves, p) {
			continue
		}
		full := filepath.Join(top, p)
		fi, err := pre.lstat(p, full)
		if err == nil && !fi.IsDir() {
			leaves[p] = true
		}
		switch {
		case err != nil:
			continue
		case fi.Mode()&os.ModeSymlink != 0:
			entries = append(entries, entry{mode: "120000", path: p, file: full, link: true, sha: pre.knownSHA(p, f, fi)})
			line, err := outsideLink(top, p)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			if line != "" {
				links = append(links, line)
			}
		case fi.IsDir():
			sha, tracked := gitlinks[p]
			if isTop(ctx, full) {
				head, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", full, "rev-parse", "HEAD"))
				if err != nil {
					return nil, nil, nil, nil, fmt.Errorf("the nested repository %s has no commit, so its tree cannot be proved", p)
				}
				sha, tracked = strings.TrimSpace(string(head)), true
			}
			if !tracked {
				continue
			}
			raw, err := hex.DecodeString(sha)
			if err != nil || len(raw) != f.size {
				return nil, nil, nil, nil, fmt.Errorf("the nested repository %s has the commit %q, not a %s id", p, sha, f.name)
			}
			entries = append(entries, entry{mode: "160000", path: p, sha: raw})
			nested = append(nested, full)
		case fi.Mode().IsRegular():
			at, seen := stampOf(f.name, fi)
			entries = append(entries, entry{mode: fileMode(fi), path: p, file: full, at: at, seen: seen, sha: pre.knownSHA(p, f, fi)})
		}
	}
	for _, p := range st.ignored {
		if !goInput(p) || under(leaves, p) {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(top, p)); err == nil && fi.Mode().IsRegular() {
			at, seen := stampOf(f.name, fi)
			ignored = append(ignored, entry{mode: fileMode(fi), path: p, file: filepath.Join(top, p), at: at, seen: seen})
		}
	}
	slices.Sort(links)
	return entries, ignored, nested, links, nil
}

func fileMode(fi os.FileInfo) string {
	if fi.Mode().Perm()&0o100 != 0 {
		return "100755"
	}
	return "100644"
}

func under(leaves map[string]bool, p string) bool {
	for i := range len(p) {
		if p[i] == '/' && leaves[p[:i]] {
			return true
		}
	}
	return false
}

func isTop(ctx context.Context, dir string) bool {
	out, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel"))
	return err == nil && samePath(strings.TrimSpace(string(out)), dir)
}

var resolvedPaths sync.Map

func resolvedPath(p string) (string, bool) {
	if v, ok := resolvedPaths.Load(p); ok {
		return v.(string), true
	}
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	resolvedPaths.Store(p, r)
	return r, true
}

func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ar, aok := resolvedPath(a)
	br, bok := resolvedPath(b)
	return aok && bok && filepath.Clean(ar) == filepath.Clean(br)
}

func listed(ctx context.Context, top string) ([]string, map[string]string, error) {
	staged, err := trace.Output(ctx, neutralGit(ctx, top, "ls-files", "-z", "--stage", "--full-name", "--", ":/"))
	if err != nil {
		return nil, nil, fmt.Errorf("git ls-files --stage: %w", err)
	}
	gitlinks := map[string]string{}
	var paths []string
	for line := range strings.SplitSeq(string(staged), "\x00") {
		meta, p, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if fields := strings.Fields(meta); len(fields) == 3 && fields[0] == "160000" {
			gitlinks[p] = fields[1]
		}
		paths = append(paths, p)
	}
	return paths, gitlinks, nil
}

func hashFiles(ctx context.Context, f format, entries []entry, since time.Time) error {
	var jobs []int
	for i := range entries {
		e := &entries[i]
		if e.file == "" || e.sha != nil {
			continue
		}
		if e.seen {
			if sha, ok := remembered(e.file, e.at); ok {
				e.sha = sha
				continue
			}
		}
		jobs = append(jobs, i)
	}
	workers := min(runtime.GOMAXPROCS(0), len(jobs))
	next := make(chan int)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			buf := make([]byte, 64<<10)
			for i := range next {
				if errs[w] == nil {
					entries[i].sha, errs[w] = blob(f, entries[i], buf)
					if errs[w] == nil && entries[i].seen {
						remember(entries[i].file, entries[i].at, entries[i].sha, since)
					}
				}
			}
		})
	}
	for _, i := range jobs {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func blob(f format, e entry, buf []byte) ([]byte, error) {
	h := f.new()
	if e.link {
		target, err := os.Readlink(e.file)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(h, "blob %d\x00%s", len(target), target)
		return h.Sum(nil), nil
	}
	file, err := os.Open(e.file)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(h, "blob %d\x00", fi.Size())
	var n int64
	for {
		read, err := file.Read(buf)
		_, _ = h.Write(buf[:read])
		n += int64(read)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if n != fi.Size() {
		return nil, fmt.Errorf("%s changed while it was hashed", e.path)
	}
	return h.Sum(nil), nil
}

type node struct {
	name  string
	mode  string
	sha   []byte
	child map[string]*node
}

func writeTree(f format, entries []entry) []byte {
	root := &node{child: map[string]*node{}}
	for _, e := range entries {
		n := root
		rest := e.path
		for {
			dir, tail, more := strings.Cut(rest, "/")
			if !more {
				n.child[dir] = &node{name: dir, mode: e.mode, sha: e.sha}
				break
			}
			c, ok := n.child[dir]
			if !ok {
				c = &node{name: dir, mode: "40000", child: map[string]*node{}}
				n.child[dir] = c
			}
			n, rest = c, tail
		}
	}
	return root.hash(f)
}

func (n *node) hash(f format) []byte {
	kids := make([]*node, 0, len(n.child))
	size := 0
	for _, c := range n.child {
		if c.child != nil {
			c.sha = c.hash(f)
		}
		kids = append(kids, c)
		size += len(c.mode) + len(c.name) + len(c.sha) + 2
	}
	slices.SortFunc(kids, (*node).compare)
	body := make([]byte, 0, size)
	for _, c := range kids {
		body = append(body, c.mode...)
		body = append(body, ' ')
		body = append(body, c.name...)
		body = append(body, 0)
		body = append(body, c.sha...)
	}
	h := f.new()
	head := append(strconv.AppendInt(append(make([]byte, 0, 24), "tree "...), int64(len(body)), 10), 0)
	h.Write(head)
	h.Write(body)
	return h.Sum(nil)
}

func (n *node) compare(o *node) int {
	short := min(len(n.name), len(o.name))
	if c := strings.Compare(n.name[:short], o.name[:short]); c != 0 {
		return c
	}
	return int(n.at(short)) - int(o.at(short))
}

func (n *node) at(i int) byte {
	switch {
	case i < len(n.name):
		return n.name[i]
	case n.child != nil:
		return '/'
	}
	return 0
}

func outsideLink(top, p string) (string, error) {
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", err
	}
	target, err := filepath.EvalSymlinks(filepath.Join(top, p))
	if err != nil {
		return "missing " + p, nil
	}
	if rel, err := filepath.Rel(root, target); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("the symlink %s points outside the repository to %s, which is not a regular file, so the tree cannot be proved", p, target)
	}
	file, err := os.Open(target)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("outside %s %s", hex.EncodeToString(sum.Sum(nil)), p), nil
}

func nestedTree(ctx context.Context, p string, depth int, since time.Time) (string, error) {
	var top string
	if out, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", p, "rev-parse", "--show-toplevel")); err == nil {
		top = filepath.Clean(strings.TrimSpace(string(out)))
	}
	if !samePath(top, p) {
		return "unchecked-out", nil
	}
	st, err := status(ctx, p)
	if err != nil {
		return "", err
	}
	return tree(ctx, p, depth+1, st, since, nil, nil)
}

// AddWorktree checks HEAD of the repository at dir out into a new detached worktree at path.
func (Repo) AddWorktree(ctx context.Context, dir, path string) error {
	return git(ctx, dir, "worktree", "add", "--detach", "--quiet", path, "HEAD")
}

// RemoveWorktree deletes the worktree at path and its administrative files.
func (Repo) RemoveWorktree(ctx context.Context, dir, path string) error {
	return git(ctx, dir, "worktree", "remove", "--force", path)
}

func git(ctx context.Context, dir string, args ...string) error {
	out, err := trace.CombinedOutput(ctx, exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...))
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Changes lists the files changed between the merge base of since and HEAD, plus staged, unstaged and untracked ones, relative to dir.
// An unknown revision is an error wrapping port.ErrInvalid; a missing merge base leaves the change unknown.
func (Repo) Changes(ctx context.Context, dir, since string) (port.Changes, error) {
	top, err := output(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return port.Changes{}, fmt.Errorf("--since needs a git repository, and %s is not one: %w", dir, port.ErrInvalid)
	}
	top = strings.TrimSpace(top)
	if _, err := output(ctx, dir, "rev-parse", "--verify", "--quiet", since+"^{commit}"); err != nil {
		return port.Changes{}, fmt.Errorf("--since %q is not a commit of this repository (fix: fetch it, or name a branch, tag or commit): %w", since, port.ErrInvalid)
	}
	base, ok := mergeBase(ctx, dir, since)
	if !ok {
		return port.Changes{Unknown: fmt.Sprintf("%s and HEAD have no merge base (a shallow clone or unrelated histories)", since)}, nil
	}
	diff, err := output(ctx, top, "diff", "--name-only", "-z", "--no-renames", "--no-relative", "--no-ext-diff", base, "--")
	if err != nil {
		return port.Changes{}, err
	}
	untracked, err := output(ctx, top, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return port.Changes{}, err
	}
	realTop, err := filepath.EvalSymlinks(top)
	if err != nil {
		return port.Changes{}, err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return port.Changes{}, err
	}
	out := port.Changes{Base: base}
	seen := map[string]bool{}
	for _, p := range append(strings.Split(diff, "\x00"), strings.Split(untracked, "\x00")...) {
		if p == "" {
			continue
		}
		rel, err := filepath.Rel(realDir, filepath.Join(realTop, filepath.FromSlash(p)))
		if err != nil {
			return port.Changes{}, err
		}
		rel = filepath.ToSlash(rel)
		if !seen[rel] {
			seen[rel] = true
			out.Files = append(out.Files, rel)
		}
	}
	slices.Sort(out.Files)
	return out, nil
}

func mergeBase(ctx context.Context, dir, since string) (string, bool) {
	out, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "merge-base", since, "HEAD"))
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func output(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := trace.Output(ctx, cmd)
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// IsRepo reports whether dir is inside a git working tree.
func (Repo) IsRepo(ctx context.Context, dir string) bool {
	out, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree"))
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// Prefix returns the path of dir relative to the top of its working tree, with a trailing slash, or "" at the top.
func (r Repo) Prefix(ctx context.Context, dir string) (string, error) {
	if prefix, ok := r.prefixInProcess(dir); ok {
		return prefix, nil
	}
	out, err := trace.Output(ctx, exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-prefix"))
	if err != nil {
		return "", fmt.Errorf("git rev-parse --show-prefix: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (r Repo) prefixInProcess(dir string) (string, bool) {
	if r.Now == nil || r.Environ == nil || !statSupported || checkEnv(r.Environ) != nil {
		return "", false
	}
	loc, err := discover(dir)
	if err != nil {
		return "", false
	}
	if _, err := loadSettings(loc.common, environ(r.Environ)); err != nil {
		return "", false
	}
	return loc.prefix, true
}

// DefaultBranch names the branch a change is measured against: the HEAD of origin when it is known, else main, else master.
func (Repo) DefaultBranch(ctx context.Context, dir string) (string, error) {
	if out, err := output(ctx, dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && strings.TrimSpace(out) != "" {
		return strings.TrimSpace(out), nil
	}
	for _, name := range []string{"main", "master"} {
		if _, err := output(ctx, dir, "rev-parse", "--verify", "--quiet", name+"^{commit}"); err == nil {
			return name, nil
		}
	}
	return "", fmt.Errorf("no default branch found: origin/HEAD is not set and there is no main or master (fix: pass --base <rev>): %w", port.ErrInvalid)
}

func branchFromGit(ctx context.Context, dir string) string {
	out, err := output(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	name := strings.TrimSpace(out)
	if err != nil || strings.ContainsAny(name, "\n\r") {
		return ""
	}
	return name
}

func safeRev(rev string) bool {
	return rev != "" && !strings.HasPrefix(rev, "-") && !strings.Contains(rev, "..") && !strings.ContainsAny(rev, " \t\n\r\\~^:?*[")
}

// RemoteURL returns the URL of the origin remote of the repository holding dir, or "" when it has none.
func RemoteURL(ctx context.Context, dir string) string {
	out, err := output(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// IsAncestor reports whether commit is an ancestor of rev, or rev itself, in the repository holding dir.
func IsAncestor(ctx context.Context, dir, commit, rev string) bool {
	if !safeRev(commit) || !safeRev(rev) {
		return false
	}
	_, err := output(ctx, dir, "merge-base", "--is-ancestor", commit, rev)
	return err == nil
}

// Subject returns the subject line of commit in the repository holding dir, or "" when git cannot name it.
func Subject(ctx context.Context, dir, commit string) string {
	if !safeRev(commit) {
		return ""
	}
	out, err := output(ctx, dir, "log", "-1", "--format=%s", commit, "--")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
