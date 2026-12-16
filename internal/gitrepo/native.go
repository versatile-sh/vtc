package gitrepo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const racyWindow = 2 * time.Second

func hashesFile(cache, top string) string {
	if cache == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(top))
	return filepath.Join(cache, hex.EncodeToString(sum[:16]))
}

var errFallback = errors.New("git is needed")

func fallback(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errFallback, fmt.Sprintf(format, args...))
}

type known struct {
	at   stamp
	sha  []byte
	info os.FileInfo
}

type nativeState struct {
	top, prefix string
	f           format
	list        listing
	paths       []string
	known       map[string]known
}

type location struct {
	top, gitDir, common, prefix string
}

func native(dir string, now time.Time, env environ, cache string) (snapshot, error) {
	return nativeOmitting(dir, now, env, cache, nil)
}

func nativeOmitting(dir string, now time.Time, env environ, cache string, omit []string) (snapshot, error) {
	if !statSupported {
		return snapshot{}, fallback("this system's file stat is not read here")
	}
	if err := checkEnv(env); err != nil {
		return snapshot{}, err
	}
	loc, err := discover(dir)
	if err != nil {
		return snapshot{}, err
	}
	cfg, err := loadSettings(loc.common, env)
	if err != nil {
		return snapshot{}, err
	}
	f, ok := formats[cfg.objectFormat]
	if !ok {
		return snapshot{}, fallback("the object format %q", cfg.objectFormat)
	}
	s := &store{gitDir: loc.gitDir, common: loc.common, f: f}
	head, err := s.resolveHead()
	if err != nil {
		return snapshot{}, err
	}
	indexFile := filepath.Join(loc.gitDir, "index")
	indexInfo, err := os.Stat(indexFile)
	if err != nil {
		return snapshot{}, fallback("the index cannot be read")
	}
	data, err := readFile(indexFile)
	if err != nil {
		return snapshot{}, fallback("the index cannot be read")
	}
	ix, err := parseIndex(data, f)
	if err != nil {
		return snapshot{}, err
	}
	if err := s.loadPacks(); err != nil {
		return snapshot{}, err
	}
	tree, err := s.commitTree(head)
	if err != nil {
		return snapshot{}, err
	}
	staged := !bytes.Equal(tree, ix.root)
	if staged {
		if err := s.countsAsStaged(tree, ix, loc.prefix, omit); err != nil {
			return snapshot{}, err
		}
	}
	short, err := s.abbreviate(head)
	if err != nil {
		return snapshot{}, err
	}
	hashes := hashesFile(cache, loc.top)
	loadHashes(hashes, loc.top)
	sc := scanner{loc: loc, f: f, ix: ix, indexTime: indexInfo.ModTime(), now: now, cfg: cfg, env: env, list: listing{omit: omit, dirty: staged}}
	st, err := sc.scan()
	if err != nil {
		return snapshot{}, err
	}
	paths := make([]string, len(ix.entries))
	for i, e := range ix.entries {
		paths[i] = e.path
	}
	saveHashes(hashes, loc.top, paths, now)
	return snapshot{head: short, native: &nativeState{top: loc.top, prefix: loc.prefix, f: f, list: st, paths: paths, known: sc.known}}, nil
}

func (s *store) countsAsStaged(head []byte, ix gitIndex, prefix string, omit []string) error {
	state := prefix + ".vtc"
	if len(omit) > 0 || ix.holds(state) {
		return fallback("the index differs from HEAD, perhaps only in paths that do not count")
	}
	held, err := s.treeHolds(head, state)
	if err != nil {
		return err
	}
	if held {
		return fallback("HEAD holds %s and the index does not", state)
	}
	return nil
}

func discover(dir string) (location, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return location{}, fallback("the folder has no absolute path")
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return location{}, fallback("the folder cannot be resolved")
	}
	startDev, ok := deviceOf(real)
	if !ok {
		return location{}, fallback("the folder cannot be read")
	}
	for d := real; ; d = filepath.Dir(d) {
		if dev, ok := deviceOf(d); !ok || dev != startDev {
			return location{}, fallback("the search for .git crosses a file system")
		}
		dotGit := filepath.Join(d, ".git")
		fi, err := os.Lstat(dotGit)
		if err == nil {
			loc, err := locate(d, dotGit, fi)
			if err != nil {
				return location{}, err
			}
			rel, err := filepath.Rel(d, real)
			if err != nil {
				return location{}, fallback("the folder is outside its work tree")
			}
			if rel != "." {
				if slices.Contains(strings.Split(filepath.ToSlash(rel), "/"), ".git") {
					return location{}, fallback("the folder is inside .git")
				}
				loc.prefix = filepath.ToSlash(rel) + "/"
			}
			return loc, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return location{}, fallback(".git cannot be read")
		}
		if looksLikeGitDir(d) {
			return location{}, fallback("%s looks like a repository folder", d)
		}
		if d == filepath.Dir(d) {
			return location{}, fallback("no repository was found")
		}
	}
}

func looksLikeGitDir(dir string) bool {
	head, err := os.Lstat(filepath.Join(dir, "HEAD"))
	if err != nil || head.IsDir() {
		return false
	}
	for _, sub := range []string{"objects", "refs"} {
		if fi, err := os.Stat(filepath.Join(dir, sub)); err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}

func locate(top, dotGit string, fi fs.FileInfo) (location, error) {
	loc := location{top: top, gitDir: dotGit, common: dotGit}
	switch {
	case fi.IsDir():
	case fi.Mode().IsRegular():
		data, err := readFile(dotGit)
		if err != nil {
			return location{}, fallback(".git cannot be read")
		}
		target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: ")
		if !ok || strings.ContainsAny(target, "\n") {
			return location{}, fallback(".git is a file with no gitdir line")
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(top, target)
		}
		loc.gitDir, loc.common = target, target
		if c, err := readFile(filepath.Join(target, "commondir")); err == nil {
			common := strings.TrimRight(string(c), "\r\n")
			if !filepath.IsAbs(common) {
				common = filepath.Join(target, common)
			}
			loc.common = filepath.Clean(common)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return location{}, fallback("commondir cannot be read")
		}
	default:
		return location{}, fallback(".git is neither a folder nor a file")
	}
	for _, need := range []string{filepath.Join(loc.gitDir, "HEAD"), filepath.Join(loc.common, "objects"), filepath.Join(loc.common, "refs")} {
		if _, err := os.Stat(need); err != nil {
			return location{}, fallback("%s is not a repository", loc.gitDir)
		}
	}
	for _, p := range []string{top, dotGit, loc.gitDir, loc.common} {
		if !ownedByMe(p) {
			return location{}, fallback("%s is owned by another user", p)
		}
	}
	return loc, nil
}

type scanner struct {
	loc       location
	f         format
	ix        gitIndex
	indexTime time.Time
	now       time.Time
	cfg       settings
	env       environ
	known     map[string]known
	attrs     bool
	changed   []string
	ex        excluder
	tracked   map[string]bool
	dirs      map[string]bool
	list      listing
}

func (sc *scanner) scan() (listing, error) {
	sc.known = map[string]known{}
	sc.tracked = make(map[string]bool, len(sc.ix.entries))
	sc.dirs = map[string]bool{"": true}
	for _, e := range sc.ix.entries {
		sc.tracked[e.path] = true
		for i := range len(e.path) {
			if e.path[i] == '/' {
				sc.dirs[e.path[:i]] = true
			}
		}
	}
	if err := sc.globalExcludes(); err != nil {
		return listing{}, err
	}
	if err := sc.compareIndex(); err != nil {
		return listing{}, err
	}
	if err := sc.walkDir(""); err != nil {
		return listing{}, err
	}
	if sc.attrs {
		for _, p := range sc.changed {
			cr, err := hasCR(filepath.Join(sc.loc.top, p))
			if err != nil || cr {
				return listing{}, fallback("attributes are set and the changed file %s has carriage returns", p)
			}
		}
	}
	slices.Sort(sc.list.untracked)
	slices.Sort(sc.list.ignored)
	return sc.list, nil
}

func (sc *scanner) globalExcludes() error {
	sc.ex.dirs = map[string]ruleList{}
	info := filepath.Join(sc.loc.common, "info", "exclude")
	files := []string{info}
	ex := sc.cfg.excludesFile
	switch {
	case ex == "":
		ex = xdgConfig("ignore", sc.env)
	case strings.HasPrefix(ex, "~/"):
		ex = filepath.Join(sc.env.get("HOME"), ex[2:])
	case !filepath.IsAbs(ex):
		return fallback("core.excludesFile is a relative path")
	}
	if ex != "" {
		files = append(files, ex)
	}
	for _, file := range files {
		data, err := readFile(file)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			continue
		}
		if err != nil {
			return fallback("the exclude file %s cannot be read", file)
		}
		sc.ex.files = append(sc.ex.files, parseRules(data, ""))
	}
	for _, name := range []string{filepath.Join(sc.loc.common, "info", "attributes"), xdgConfig("attributes", sc.env), "/etc/gitattributes"} {
		if err := sc.attributes(name); err != nil {
			return err
		}
	}
	return nil
}

func (sc *scanner) attributes(file string) error {
	if file == "" {
		return nil
	}
	data, err := readFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fallback("the attributes file %s cannot be read", file)
	}
	sc.attrs = true
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if strings.HasPrefix(fields[0], "[attr]") {
			return fallback("an attributes file defines a macro")
		}
		for _, a := range fields[1:] {
			name, value, _ := strings.Cut(strings.TrimLeft(a, "-!"), "=")
			switch {
			case name == "filter" || name == "ident" || name == "working-tree-encoding" || name == "encoding":
				return fallback("the attribute %s converts content", name)
			case name == "crlf" && !strings.HasPrefix(a, "-"):
				return fallback("the attribute crlf converts content")
			case name == "eol" && value != "lf":
				return fallback("the attribute eol=%s converts content", value)
			}
		}
	}
	return nil
}

func (sc *scanner) racy(t time.Time, limit time.Time) bool {
	return !t.Before(limit.Add(-racyWindow))
}

func (sc *scanner) compareIndex() error {
	type job struct {
		e  indexEntry
		at stamp
	}
	var jobs []job
	for _, e := range sc.ix.entries {
		if sc.list.skips(e.path, sc.loc.prefix) {
			continue
		}
		fi, err := os.Lstat(filepath.Join(sc.loc.top, e.path))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotDir) {
			sc.list.dirty = true
			continue
		}
		if err != nil {
			return fallback("%s cannot be read", e.path)
		}
		mode, ok := worktreeMode(fi)
		if !ok {
			return fallback("%s is tracked and is now a folder or a special file", e.path)
		}
		at, _ := stampOf(sc.f.name, fi)
		st, _ := rawStat(fi)
		if mode == e.mode && st.matches(e) && !sc.racy(st.mtimeTime(), sc.indexTime) && !sc.racy(st.mtimeTime(), sc.now) && !sc.racy(st.ctimeTime(), sc.now) {
			sc.known[e.path] = known{at: at, sha: e.sha, info: fi}
			continue
		}
		if sha, ok := remembered(filepath.Join(sc.loc.top, e.path), at); ok && mode == e.mode {
			if !bytes.Equal(sha, e.sha) {
				sc.list.dirty = true
				if e.mode != 0o120000 {
					sc.changed = append(sc.changed, e.path)
				}
				continue
			}
			sc.known[e.path] = known{at: at, sha: sha, info: fi}
			continue
		}
		jobs = append(jobs, job{e, at})
	}
	results := make([]struct {
		sha []byte
		err error
	}, len(jobs))
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), len(jobs)) {
		wg.Go(func() {
			buf := make([]byte, 64<<10)
			for i := range next {
				j := jobs[i]
				e := entry{path: j.e.path, file: filepath.Join(sc.loc.top, j.e.path), link: j.e.mode == 0o120000}
				results[i].sha, results[i].err = hashBlob(sc.f, e, buf)
			}
		})
	}
	for i := range jobs {
		next <- i
	}
	close(next)
	wg.Wait()
	for i, j := range jobs {
		r := results[i]
		if r.err != nil {
			return fallback("%s cannot be hashed", j.e.path)
		}
		fi, err := os.Lstat(filepath.Join(sc.loc.top, j.e.path))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotDir) {
			sc.list.dirty = true
			continue
		}
		if err != nil {
			return fallback("%s cannot be read", j.e.path)
		}
		mode, _ := worktreeMode(fi)
		if mode != j.e.mode || !bytes.Equal(r.sha, j.e.sha) {
			sc.list.dirty = true
			if mode == j.e.mode && j.e.mode != 0o120000 {
				sc.changed = append(sc.changed, j.e.path)
			}
			continue
		}
		if at, _ := stampOf(sc.f.name, fi); at == j.at && !sc.racy(time.Unix(0, at.ctime), sc.now) && !sc.racy(time.Unix(0, at.mtime), sc.now) {
			sc.known[j.e.path] = known{at: j.at, sha: r.sha}
			remember(filepath.Join(sc.loc.top, j.e.path), j.at, r.sha, sc.now)
		}
	}
	return nil
}

var hashBlob = blob

func worktreeMode(fi fs.FileInfo) (uint32, bool) {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return 0o120000, true
	case fi.Mode().IsRegular():
		if fi.Mode().Perm()&0o100 != 0 {
			return 0o100755, true
		}
		return 0o100644, true
	}
	return 0, false
}

func (sc *scanner) walkDir(rel string) error {
	full := filepath.Join(sc.loc.top, filepath.FromSlash(rel))
	entries, err := os.ReadDir(full)
	if err != nil {
		return fallback("the folder %s cannot be read", rel)
	}
	for _, e := range entries {
		if e.Name() == ".gitignore" {
			if !e.Type().IsRegular() {
				return fallback("%s.gitignore is not a regular file", rel)
			}
			data, err := readFile(filepath.Join(full, ".gitignore"))
			if err != nil {
				return fallback("%s.gitignore cannot be read", rel)
			}
			sc.ex.dirs[rel] = parseRules(data, rel)
		}
		if e.Name() == ".gitattributes" {
			if err := sc.attributes(filepath.Join(full, ".gitattributes")); err != nil {
				return err
			}
		}
	}
	for _, e := range entries {
		name := e.Name()
		if name == ".git" {
			if rel != "" {
				return fallback("%s holds a nested repository", rel)
			}
			continue
		}
		p := rel + name
		if sc.list.skips(p, sc.loc.prefix) {
			continue
		}
		switch t := e.Type(); {
		case t.IsDir():
			ex, err := sc.ex.excluded(p, true)
			if err != nil {
				return fallback("an ignore pattern is malformed")
			}
			if sc.dirs[p] {
				if ex {
					return fallback("%s is ignored and holds tracked files", p)
				}
				if err := sc.walkDir(p + "/"); err != nil {
					return err
				}
				continue
			}
			if sc.tracked[p] {
				continue
			}
			if ex {
				sc.list.ignored = append(sc.list.ignored, p+"/")
				continue
			}
			if err := sc.walkDir(p + "/"); err != nil {
				return err
			}
		case t.IsRegular() || t&fs.ModeSymlink != 0:
			if sc.tracked[p] {
				continue
			}
			if sc.dirs[p] {
				return fallback("%s is a file where the index has a folder", p)
			}
			ex, err := sc.ex.excluded(p, false)
			if err != nil {
				return fallback("an ignore pattern is malformed")
			}
			if ex {
				sc.list.ignored = append(sc.list.ignored, p)
				continue
			}
			sc.list.dirty = true
			sc.list.untracked = append(sc.list.untracked, p)
		default:
			return fallback("%s is a special file", p)
		}
	}
	return nil
}

func hasCR(file string) (bool, error) {
	data, err := readFile(file)
	return bytes.IndexByte(data, '\r') >= 0, err
}

func readFile(name string) ([]byte, error) {
	return os.ReadFile(filepath.Clean(name))
}

func openFile(name string) (*os.File, error) {
	return os.Open(filepath.Clean(name))
}
