package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"hash"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/gotest/gocache"
)

const listSettled = 2 * time.Second

type listEntry struct {
	Stamps  string
	Racy    [][2]string
	Embeds  []string
	Content string
	Modules string
	Native  bool
	Others  []string
	Sum     string
}

type listKey struct {
	name  string
	roots []string
	local map[string]bool
	fixed []string
	stamp func(string) (string, time.Time, bool)
	since time.Time
}

func (c goCLI) list(ctx context.Context, dir, name string, args []string) ([]byte, error) {
	key, ok := c.listKey(ctx, dir, name, args)
	if !ok {
		return c.cli.Run(ctx, dir, name, args...)
	}
	before, ok := key.scan()
	if !ok {
		return c.cli.Run(ctx, dir, name, args...)
	}
	file := filepath.Join(c.cache, "vtc", "golist", key.name)
	kept, out, found := readListCache(file)
	if found && before.holds(kept) {
		return out, nil
	}
	content, embeds, readable := before.content()
	entry := listEntry{Stamps: before.stamps, Racy: before.racyContents(), Embeds: embeds, Content: content}
	if readable && found && kept.Content == content {
		writeListCache(file, entry, out)
		return out, nil
	}
	strict, sure := key.strict(before)
	if !readable || !sure {
		return c.cli.Run(ctx, dir, name, args...)
	}
	entry.Modules = before.modules()
	var read fileListing
	vouched := found && kept.Native && kept.Modules == entry.Modules
	if vouched {
		read = c.readListing(ctx, dir, args)
		vouched = read.ok && !slices.ContainsFunc(read.others, func(o string) bool { return !slices.Contains(kept.Others, o) })
		entry.Native, entry.Others = true, kept.Others
	}
	if vouched {
		out = read.out
	} else {
		reading := make(chan fileListing, 1)
		go func() { reading <- c.readListing(ctx, dir, args) }()
		var err error
		out, err = c.cli.Run(ctx, dir, name, args...)
		read = <-reading
		if err != nil {
			return out, err
		}
		entry.Native, entry.Others = read.ok && bytes.Equal(read.out, out), read.others
	}
	if key.still(strict, entry) {
		writeListCache(file, entry, out)
	} else if vouched {
		return c.cli.Run(ctx, dir, name, args...)
	}
	return out, nil
}

type fileListing struct {
	out    []byte
	others []string
	ok     bool
}

func (c goCLI) readListing(ctx context.Context, dir string, args []string) fileListing {
	words, paths := testFileArgs(args[1:])
	if len(paths) > 0 || len(words) != len(args)-1 {
		return fileListing{}
	}
	var flags, patterns []string
	for i := 0; i < len(words); i++ {
		switch w := words[i]; {
		case !strings.HasPrefix(w, "-"):
			patterns = append(patterns, w)
		case (strings.TrimLeft(w, "-") == "tags" || strings.TrimLeft(w, "-") == "mod") && i+1 < len(words):
			flags = append(flags, w, words[i+1])
			i++
		default:
			flags = append(flags, w)
		}
	}
	pkgs, others, why := gotest.NativePackages(ctx, c, dir, flags, patterns)
	if why != "" {
		return fileListing{}
	}
	return fileListing{out: []byte(strings.Join(pkgs, "\n") + "\n"), others: others, ok: true}
}

func (c goCLI) listKey(ctx context.Context, dir, name string, args []string) (listKey, bool) {
	if !gocache.Supported || name != "go" || len(args) < 2 || args[0] != "list" {
		return listKey{}, false
	}
	words, paths := testFileArgs(args[1:])
	if !plainListArgs(words) {
		return listKey{}, false
	}
	env := Env{Dir: dir, Environ: c.cli.Environ, Cache: c.cache}
	envKey, cacheable := goEnvKey(env, nil)
	if !cacheable {
		return listKey{}, false
	}
	out, err := goEnvOutput(context.WithValue(ctx, goEnvMemoKey{}, (*goEnvMemo)(nil)), env, nil)
	var vars map[string]string
	if err != nil || json.Unmarshal(out, &vars) != nil {
		return listKey{}, false
	}
	if vars["GOMOD"] == "" || vars["GOMOD"] == os.DevNull || !plainListArgs(strings.Fields(vars["GOFLAGS"])) || strings.ContainsAny(vars["GOFLAGS"], `'"`) {
		return listKey{}, false
	}
	walked, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return listKey{}, false
	}
	root := filepath.Dir(vars["GOMOD"])
	roots, local, ok := walkRoots(walked, vars["GOMOD"], words)
	if !ok {
		return listKey{}, false
	}
	work := vars["GOWORK"]
	if work == "off" {
		work = ""
	}
	if work != "" {
		if len(paths) > 0 {
			return listKey{}, false
		}
		if roots, ok = workspaceRoots(work, roots, local); !ok {
			return listKey{}, false
		}
	}
	if len(paths) > 0 {
		top, err := filepath.EvalSymlinks(root)
		if module := modulePath(vars["GOMOD"]); err != nil || top != walked || module == "" || slices.ContainsFunc(paths, func(p string) bool {
			rel, below := strings.CutPrefix(p, module+"/")
			return p != module && (!below || !walkReaches(walked, filepath.Join(walked, filepath.FromSlash(rel))))
		}) {
			return listKey{}, false
		}
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "listing 2\nenv %s\ndir %q\nargs %q\n", envKey, dir, args)
	k := listKey{
		name: hex.EncodeToString(sum.Sum(nil)), roots: roots, local: local, stamp: gocache.Stamp, since: c.clock().Add(-listSettled),
		fixed: []string{vars["GOMOD"], filepath.Join(root, "go.sum"), filepath.Join(root, "vendor", "modules.txt"), vars["GOMODCACHE"]},
	}
	if work != "" {
		at := filepath.Dir(work)
		k.fixed = slices.Concat([]string{work, work + ".sum", filepath.Join(at, "vendor", "modules.txt")}, k.fixed)
		for _, used := range slices.Sorted(maps.Keys(local)) {
			k.fixed = slices.Concat([]string{filepath.Join(used, "go.sum")}, k.fixed)
		}
	}
	if c.stamp != nil {
		k.stamp = c.stamp
	}
	return k, true
}

func testFileArgs(words []string) (plain, paths []string) {
	if !slices.ContainsFunc(words, func(w string) bool { return w == gotest.TestFilesJSON || w == gotest.PackageTestFilesJSON }) {
		return words, nil
	}
	for _, w := range words {
		switch {
		case w == gotest.TestFilesJSON || w == gotest.PackageTestFilesJSON:
		case strings.HasPrefix(w, "-") || strings.HasPrefix(w, ".") || strings.Contains(w, "...") || strings.Contains(w, "@"):
			plain = append(plain, w)
		default:
			paths = append(paths, w)
		}
	}
	return plain, paths
}

func plainListArgs(words []string) bool {
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") {
			if !relativePattern(w) {
				return false
			}
			continue
		}
		flag, _, hasValue := strings.Cut(strings.TrimLeft(w, "-"), "=")
		switch flag {
		case "race", "msan", "asan":
		case "tags", "mod":
			if !hasValue {
				i++
			}
		default:
			return false
		}
	}
	return true
}

func walkRoots(dir, gomod string, words []string) (roots []string, local map[string]bool, ok bool) {
	data, err := os.ReadFile(filepath.Clean(gomod))
	if err != nil {
		return nil, nil, false
	}
	roots, local = []string{dir}, map[string]bool{}
	add := func(path string) (string, bool) {
		real, err := filepath.EvalSymlinks(path)
		if err == nil && !slices.ContainsFunc(roots, func(r string) bool { return walkReaches(r, real) }) {
			roots = append(roots, real)
		}
		return real, err == nil
	}
	for _, w := range words {
		if !strings.HasPrefix(w, ".") {
			continue
		}
		if _, ok := add(filepath.Join(dir, filepath.FromSlash(strings.TrimSuffix(w, "...")))); !ok {
			return nil, nil, false
		}
	}
	for _, target := range strings.Split(string(data), "=>")[1:] {
		words := strings.Fields(target)
		if len(words) == 0 {
			return nil, nil, false
		}
		t := strings.Trim(words[0], "\"`")
		if !strings.HasPrefix(t, ".") && !strings.HasPrefix(t, "/") && !strings.HasPrefix(t, `\`) && (len(t) < 2 || t[1] != ':') {
			continue
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(gomod), t)
		}
		real, ok := add(t)
		if !ok {
			return nil, nil, false
		}
		local[real] = true
	}
	return roots, local, true
}

func workspaceRoots(gowork string, roots []string, local map[string]bool) ([]string, bool) {
	data, err := os.ReadFile(filepath.Clean(gowork))
	if err != nil {
		return nil, false
	}
	used, ok := workspaceFolders(string(data))
	if !ok || len(used) == 0 {
		return nil, false
	}
	for _, u := range used {
		if !filepath.IsAbs(u) {
			u = filepath.Join(filepath.Dir(gowork), filepath.FromSlash(u))
		}
		real, err := filepath.EvalSymlinks(u)
		if err != nil {
			return nil, false
		}
		if !slices.ContainsFunc(roots, func(r string) bool { return walkReaches(r, real) }) {
			roots = append(roots, real)
		}
		if real != roots[0] {
			local[real] = true
		}
	}
	return roots, true
}

func workspaceFolders(text string) ([]string, bool) {
	var out []string
	block := ""
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "//")
		words := strings.Fields(line)
		switch {
		case len(words) == 0:
			continue
		case block != "" && words[0] == ")":
			block = ""
			continue
		case block == "" && len(words) == 2 && words[1] == "(":
			block = words[0]
			continue
		}
		verb := block
		if verb == "" {
			verb, words = words[0], words[1:]
		}
		switch verb {
		case "use":
			if len(words) != 1 || strings.ContainsAny(words[0], "\"`") {
				return nil, false
			}
			out = append(out, words[0])
		case "go", "toolchain", "godebug":
		default:
			return nil, false
		}
	}
	return out, block == ""
}

func walkReaches(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return rel == "." || !slices.ContainsFunc(strings.Split(rel, string(filepath.Separator)), func(elem string) bool {
		return strings.HasPrefix(elem, ".") || strings.HasPrefix(elem, "_") || elem == "testdata"
	})
}

func relativePattern(p string) bool {
	if p != "." && !strings.HasPrefix(p, "./") {
		return false
	}
	base := strings.TrimSuffix(strings.TrimSuffix(p, "/..."), "...")
	return !slices.Contains(strings.Split(filepath.ToSlash(base), "/"), "..") && !strings.Contains(base, "...")
}

type source struct {
	path  string
	local bool
	head  sourceHead
}

type listTree struct {
	names   bytes.Buffer
	fixed   bytes.Buffer
	local   bytes.Buffer
	sources []source
	racy    []string
	stamps  string
	folders []string
}

func (k listKey) scan() (*listTree, bool) {
	t := &listTree{}
	var stamps strings.Builder
	var reader contentReader
	var line lineBuf
	add := func(path string) (string, bool) {
		st, changed, ok := k.stamp(path)
		if !ok {
			return "", false
		}
		if !changed.Before(k.since) {
			t.racy = append(t.racy, path)
		}
		line.text(&stamps, path, st)
		return st, true
	}
	for _, f := range k.fixed[:len(k.fixed)-1] {
		if _, ok := add(f); !ok {
			return nil, false
		}
		line.text(&t.fixed, f, string(reader.read(f)))
	}
	if modules := k.fixed[len(k.fixed)-1]; modules != "" {
		st, ok := add(modules)
		if !ok {
			return nil, false
		}
		line.text(&t.fixed, modules, st+" "+string(reader.read(modules)))
	}
	visit := func(root string) error {
		fmt.Fprintf(&t.names, "in %q\n", root)
		inside := ""
		return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if inside != "" && !strings.HasPrefix(path, inside+string(filepath.Separator)) {
				inside = ""
			}
			if inside == "" && d.IsDir() && k.local[path] {
				inside = path
			}
			if path != root {
				if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if !d.IsDir() && d.Type()&fs.ModeSymlink == 0 && !listedName(name) {
					return nil
				}
				line.mode(&t.names, path, d.Type())
				if inside != "" {
					line.mode(&t.local, path, d.Type())
				}
				if d.IsDir() && name == "testdata" {
					return filepath.SkipDir
				}
			}
			if d.IsDir() {
				t.folders = append(t.folders, path)
				return nil
			}
			if name != "go.mod" && !strings.HasSuffix(name, ".go") {
				return nil
			}
			t.sources = append(t.sources, source{path: path, local: inside != ""})
			if _, ok := add(path); !ok {
				return fs.ErrInvalid
			}
			return nil
		})
	}
	for _, root := range k.roots {
		if visit(root) != nil {
			return nil, false
		}
	}
	t.stamps = digestOf(t.names.String(), stamps.String())
	return t, true
}

func (k listKey) strict(t *listTree) (string, bool) {
	var folders strings.Builder
	var line lineBuf
	for _, folder := range t.folders {
		st, _, ok := k.stamp(folder)
		if !ok {
			return "", false
		}
		line.text(&folders, folder, st)
	}
	return digestOf(t.stamps, folders.String()), true
}

func (k listKey) still(strict string, e listEntry) bool {
	t, ok := k.scan()
	if !ok || !t.holds(e) {
		return false
	}
	now, ok := k.strict(t)
	return ok && now == strict
}

type lineBuf []byte

func (l *lineBuf) text(w io.Writer, path, rest string) {
	*l = append(strconv.AppendQuote((*l)[:0], path), ' ')
	*l = append(append(*l, rest...), '\n')
	_, _ = w.Write(*l)
}

func (l *lineBuf) mode(w io.Writer, path string, m fs.FileMode) {
	*l = append(strconv.AppendQuote((*l)[:0], path), ' ')
	*l = append(strconv.AppendUint(*l, uint64(uint32(m)), 8), '\n')
	_, _ = w.Write(*l)
}

func (t *listTree) racyContents() [][2]string {
	var reader contentReader
	out := make([][2]string, len(t.racy))
	for i, path := range t.racy {
		out[i] = [2]string{path, string(reader.read(path))}
	}
	return out
}

func (t *listTree) holds(e listEntry) bool {
	if e.Stamps != t.stamps {
		return false
	}
	var reader contentReader
	for _, r := range e.Racy {
		if string(reader.read(r[0])) != r[1] {
			return false
		}
	}
	for _, line := range e.Embeds {
		root, sum, _ := strings.Cut(line, "\x00")
		if now, ok := embedded(root); !ok || now != sum {
			return false
		}
	}
	return true
}

func (t *listTree) content() (sum string, embeds []string, ok bool) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), len(t.sources)) {
		wg.Go(func() {
			for i := range next {
				t.sources[i].head = headOf(t.sources[i].path)
			}
		})
	}
	for i := range t.sources {
		next <- i
	}
	close(next)
	wg.Wait()
	digest := sha256.New()
	digest.Write(t.fixed.Bytes())
	digest.Write(t.names.Bytes())
	roots := map[string]bool{}
	for _, s := range t.sources {
		if s.head.sum == "" {
			return "", nil, false
		}
		fmt.Fprintf(digest, "%q %s\n", s.path, s.head.sum)
		for _, r := range s.head.embeds {
			roots[r] = true
		}
	}
	for _, r := range slices.Sorted(maps.Keys(roots)) {
		now, ok := embedded(r)
		if !ok {
			return "", nil, false
		}
		fmt.Fprintf(digest, "embed %q %s\n", r, now)
		embeds = append(embeds, r+"\x00"+now)
	}
	return hex.EncodeToString(digest.Sum(nil)), embeds, true
}

func (t *listTree) modules() string {
	digest := sha256.New()
	digest.Write(t.fixed.Bytes())
	digest.Write(t.local.Bytes())
	for _, s := range t.sources {
		if !s.local && filepath.Base(s.path) != "go.mod" {
			continue
		}
		fmt.Fprintf(digest, "%q %s\n", s.path, s.head.sum)
		for _, r := range s.head.embeds {
			now, _ := embedded(r)
			fmt.Fprintf(digest, "embed %q %s\n", r, now)
		}
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func digestOf(parts ...string) string {
	sum := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(sum, "%d:%s", len(p), p)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

var listedExt = map[string]bool{
	".go": true, ".c": true, ".cc": true, ".cpp": true, ".cxx": true, ".m": true, ".h": true, ".hh": true, ".hpp": true, ".hxx": true, ".f": true,
	".F": true, ".for": true, ".f90": true, ".s": true, ".S": true, ".sx": true, ".swig": true, ".swigcxx": true, ".syso": true,
}

func listedName(name string) bool {
	return name == "go.mod" || listedExt[filepath.Ext(name)]
}

type sourceHead struct {
	sum    string
	embeds []string
}

func headOf(path string) sourceHead {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return sourceHead{}
	}
	head := data
	var embeds []string
	if strings.HasSuffix(path, ".go") {
		end, embed, ok := sourceHeader(data)
		switch {
		case ok && embed:
			embeds = embedRoots(filepath.Dir(path), data)
		case ok:
			head = data[:end]
		}
	}
	sum := sha256.Sum256(head)
	return sourceHead{sum: hex.EncodeToString(sum[:]), embeds: embeds}
}

func sourceHeader(src []byte) (end int, embed, ok bool) {
	if bytes.IndexByte(src, 0) >= 0 {
		return 0, false, false
	}
	var s scanner.Scanner
	set := token.NewFileSet()
	file := set.AddFile("", set.Base(), len(src))
	s.Init(file, src, func(token.Position, string) {}, 0)
	next := func() (int, token.Token, string) {
		pos, tok, lit := s.Scan()
		return file.Offset(pos), tok, lit
	}
	if _, tok, _ := next(); tok != token.PACKAGE {
		return 0, false, false
	}
	if _, tok, _ := next(); tok != token.IDENT {
		return 0, false, false
	}
	at, tok, _ := next()
	if tok != token.SEMICOLON {
		return 0, false, false
	}
	for {
		end = len(src)
		if nl := bytes.IndexByte(src[at:], '\n'); nl >= 0 {
			end = at + nl + 1
		}
		if _, tok, _ := next(); tok != token.IMPORT {
			return end, embed, s.ErrorCount == 0
		}
		depth := 0
		for {
			pos, tok, lit := next()
			switch tok {
			case token.LPAREN:
				depth++
			case token.RPAREN:
				depth--
			case token.STRING:
				p, err := strconv.Unquote(lit)
				embed = embed || err != nil || p == "embed"
			case token.SEMICOLON, token.IDENT, token.PERIOD:
			default:
				return 0, false, false
			}
			if tok == token.SEMICOLON && depth <= 0 {
				at = pos
				break
			}
		}
	}
}

func embedRoots(dir string, src []byte) []string {
	var out []string
	for line := range bytes.Lines(src) {
		_, args, found := bytes.Cut(line, []byte("//go:embed"))
		if !found {
			continue
		}
		if bytes.ContainsAny(args, "\"`") {
			return []string{dir}
		}
		for _, pattern := range strings.Fields(string(args)) {
			first, _, _ := strings.Cut(strings.TrimPrefix(pattern, "all:"), "/")
			if first == "" || first == "." || first == ".." || strings.ContainsAny(first, `*?[\`) {
				return []string{dir}
			}
			out = append(out, filepath.Join(dir, first))
		}
	}
	return out
}

const embedLimit = 20000

func embedded(root string) (string, bool) {
	sum := sha256.New()
	n := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root && errors.Is(err, fs.ErrNotExist) {
				fmt.Fprintln(sum, "absent")
				return nil
			}
			return err
		}
		if n++; n > embedLimit {
			return fs.ErrInvalid
		}
		fmt.Fprintf(sum, "%q %o\n", path, uint32(d.Type()))
		if d.IsDir() && path != root && (d.Name() == ".git" || d.Name() == stateDir) {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return "", false
	}
	return hex.EncodeToString(sum.Sum(nil)), true
}

type contentReader struct {
	sum  hash.Hash
	buf  []byte
	text []byte
}

var absent = []byte("absent")

func (r *contentReader) read(path string) []byte {
	if r.sum == nil {
		r.sum, r.buf = sha256.New(), make([]byte, 32<<10)
	}
	r.sum.Reset()
	kind := r.digest(path)
	if kind == "" {
		return absent
	}
	r.text = hex.AppendEncode(append(r.text[:0], kind...), r.sum.Sum(r.buf[:0]))
	return r.text
}

func (r *contentReader) digest(path string) string {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return ""
	}
	defer f.Close()
	for {
		n, err := f.Read(r.buf)
		r.sum.Write(r.buf[:n])
		switch {
		case errors.Is(err, io.EOF):
			return "file "
		case err != nil:
			return r.names(path)
		}
	}
}

func (r *contentReader) names(path string) string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return ""
	}
	r.sum.Reset()
	for _, e := range entries {
		fmt.Fprintf(r.sum, "%q %o\n", e.Name(), uint32(e.Type()))
	}
	return "dir "
}

func readListCache(file string) (listEntry, []byte, bool) {
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return listEntry{}, nil, false
	}
	head, out, found := bytes.Cut(data, []byte("\n"))
	var e listEntry
	if !found || json.Unmarshal(head, &e) != nil || e.Stamps == "" || e.Content == "" || e.Sum != listSum(out) {
		return listEntry{}, nil, false
	}
	return e, out, true
}

func listSum(out []byte) string {
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:])
}

func writeListCache(file string, e listEntry, out []byte) {
	e.Sum = listSum(out)
	head, err := json.Marshal(e)
	if err != nil || os.MkdirAll(filepath.Dir(file), 0o750) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "tmp-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(slices.Concat(head, []byte("\n"), out))
	if tmp.Close() != nil || werr != nil || os.Rename(tmp.Name(), file) != nil {
		_ = os.Remove(tmp.Name())
	}
}
