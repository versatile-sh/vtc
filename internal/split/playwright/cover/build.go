package cover

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxBuildFiles = 100_000
	maxBuildBytes = 256 << 20
	labelBytes    = 6
)

var (
	// ErrNoBuild is returned when the build directory does not exist.
	ErrNoBuild = errors.New("the build directory does not exist")

	markOpen  = "\x00\x01"
	markClose = "\x01\x00"
	textExts  = []string{".js", ".mjs", ".cjs", ".css", ".html", ".htm", ".json", ".map", ".svg", ".txt", ".xml", ".webmanifest"}
)

// Build is the served build a coverage map was recorded on: its directory as the step names it and a digest of its files, with the bundler
// hash left out of every name and every reference to a name.
type Build struct {
	Dir    string            `json:"dir"`
	Digest string            `json:"digest"`
	Files  map[string]string `json:"files"`
}

// Snapshot is a build directory read for comparison: its Build, the digest of each file's bytes by path, the normalised name of each path
// and the oldest modification time.
type Snapshot struct {
	Build  Build
	Raw    map[string]string
	Names  map[string]string
	Oldest time.Time
}

// Same reports whether two builds hold the same files, each with the same content once hashes are taken out of names and references.
func (b Build) Same(o Build) bool { return b.Digest != "" && b.Digest == o.Digest }

// Changed lists, sorted and capped at limit, the normalised paths that are in only one of the builds or hold other content.
func (b Build) Changed(o Build, limit int) []string {
	var out []string
	for p, sum := range b.Files {
		if o.Files[p] != sum {
			out = append(out, p)
		}
	}
	for p := range o.Files {
		if _, ok := b.Files[p]; !ok {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ReadBuild reads the build directory dir, which the step names as declared. It refuses a symbolic link, a directory too large and a name
// that cannot be told apart from another once hashes are taken out.
func ReadBuild(dir, declared string) (Snapshot, error) {
	top, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return Snapshot{}, ErrNoBuild
	}
	if err != nil {
		return Snapshot{}, err
	}
	defer func() { _ = top.Close() }()
	fsys := top.FS()
	files := map[string][]byte{}
	raw := map[string]string{}
	var oldest time.Time
	var total int64
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if total += info.Size(); total > maxBuildBytes || len(files) >= maxBuildFiles {
			return errors.New("the build directory is too large")
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		files[p] = data
		sum := sha256.Sum256(data)
		raw[p] = hex.EncodeToString(sum[:])
		if mod := info.ModTime(); oldest.IsZero() || mod.Before(oldest) {
			oldest = mod
		}
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	if len(files) == 0 {
		return Snapshot{}, errors.New("the build directory holds no file")
	}
	sums, names, err := Normalise(files)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Build: Build{Dir: declared, Digest: digestOf(sums), Files: sums}, Raw: raw, Names: names, Oldest: oldest}, nil
}

// Normalise returns the digest of each file by normalised path, and each path's normalised path: a bundler hash is left out of a name
// and of every reference to it, and files that share a name without it are told apart by their own content.
func Normalise(files map[string][]byte) (sums, names map[string]string, err error) {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	type entry struct {
		rel, stable, key string
		ambiguous        bool
	}
	entries := make([]entry, len(paths))
	groups := map[string]int{}
	hashed := map[string]int{}
	for i, p := range paths {
		base := path.Base(p)
		stable := stableName(base)
		key := path.Join(path.Dir(p), stable)
		entries[i] = entry{rel: p, stable: stable, key: key}
		groups[key]++
		if stable != base {
			if prev, dup := hashed[base]; dup {
				return nil, nil, fmt.Errorf("%s and %s have the same name", paths[prev], p)
			}
			hashed[base] = i
		}
	}
	hashedNames := make([]string, 0, len(hashed))
	for base := range hashed {
		hashedNames = append(hashedNames, base)
	}
	sort.Slice(hashedNames, func(a, b int) bool {
		if len(hashedNames[a]) != len(hashedNames[b]) {
			return len(hashedNames[a]) > len(hashedNames[b])
		}
		return hashedNames[a] < hashedNames[b]
	})
	var pairs []string
	for _, base := range hashedNames {
		i := hashed[base]
		e := &entries[i]
		e.ambiguous = groups[e.key] > 1
		to := e.stable
		if e.ambiguous {
			to += markOpen + strconv.Itoa(i) + markClose
		}
		pairs = append(pairs, base, to)
	}
	replacer := strings.NewReplacer(pairs...)
	first := make([]string, len(entries))
	for i, e := range entries {
		if !isText(e.rel) {
			continue
		}
		if bytes.Contains(files[e.rel], []byte(markOpen)) {
			return nil, nil, fmt.Errorf("%s holds a byte sequence that normalisation reserves", e.rel)
		}
		first[i] = replacer.Replace(string(files[e.rel]))
	}
	labels := make([]string, len(entries))
	for i, e := range entries {
		if e.ambiguous {
			body := []byte(dropMarks(first[i]))
			if !isText(e.rel) {
				body = files[e.rel]
			}
			sum := sha256.Sum256(body)
			labels[i] = hex.EncodeToString(sum[:labelBytes])
		}
	}
	sums = make(map[string]string, len(entries))
	names = make(map[string]string, len(entries))
	taken := map[string]int{}
	for i, e := range entries {
		var sum [sha256.Size]byte
		if isText(e.rel) {
			sum = sha256.Sum256([]byte(fillMarks(first[i], labels)))
		} else {
			sum = sha256.Sum256(files[e.rel])
		}
		name := e.key
		if e.ambiguous {
			name += "~" + labels[i]
		}
		if taken[name]++; taken[name] > 1 {
			name += "#" + strconv.Itoa(taken[name])
		}
		sums[name] = hex.EncodeToString(sum[:])
		names[e.rel] = name
	}
	return sums, names, nil
}

func digestOf(sums map[string]string) string {
	names := make([]string, 0, len(sums))
	for p := range sums {
		names = append(names, p)
	}
	slices.Sort(names)
	h := sha256.New()
	for _, p := range names {
		_, _ = h.Write([]byte(p + "\x00" + sums[p] + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func isText(rel string) bool {
	return slices.Contains(textExts, strings.ToLower(path.Ext(rel)))
}

func hashToken(t string) bool {
	if len(t) != 8 {
		return false
	}
	var digits int
	var upper, lower bool
	for i := range len(t) {
		switch c := t[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= 'a' && c <= 'z':
			lower = true
		case c == '_' || c == '-':
		default:
			return false
		}
	}
	return (digits > 0 && digits < len(t)) || (upper && lower)
}

func stableName(base string) string {
	name, tail := base, ""
	if strings.HasSuffix(name, ".map") {
		name, tail = strings.TrimSuffix(name, ".map"), ".map"
	}
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if len(stem) > 9 {
		if sep := stem[len(stem)-9]; (sep == '-' || sep == '.') && hashToken(stem[len(stem)-8:]) {
			return stem[:len(stem)-9] + ext + tail
		}
	}
	return base
}

func dropMarks(s string) string {
	return mapMarks(s, func(string) string { return "" })
}

func fillMarks(s string, labels []string) string {
	if !strings.Contains(s, markOpen) {
		return s
	}
	return mapMarks(s, func(index string) string {
		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || i >= len(labels) {
			return ""
		}
		return "~" + labels[i]
	})
}

func mapMarks(s string, with func(index string) string) string {
	if !strings.Contains(s, markOpen) {
		return s
	}
	var b strings.Builder
	for {
		i := strings.Index(s, markOpen)
		if i < 0 {
			break
		}
		j := strings.Index(s[i:], markClose)
		if j < 0 {
			break
		}
		b.WriteString(s[:i])
		b.WriteString(with(s[i+len(markOpen) : i+j]))
		s = s[i+j+len(markClose):]
	}
	b.WriteString(s)
	return b.String()
}

// Serves checks that the pages ran this build: every script loaded from an origin that serves a file of it equals that file, and some did.
// It returns why not, or an empty string.
func (s Snapshot) Serves(scripts []Served) string {
	matched := map[string]bool{}
	var stray []Served
	for _, sc := range scripts {
		u, err := url.Parse(sc.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		origin := u.Scheme + "://" + u.Host
		rel, html := s.fileOf(u.Path)
		switch {
		case rel == "":
			stray = append(stray, sc)
		case html:
			matched[origin] = true
		case s.Raw[rel] != sc.SHA:
			return fmt.Sprintf("the page loaded %s, which is not the file %s of the build directory", sc.URL, rel)
		default:
			matched[origin] = true
		}
	}
	if len(matched) == 0 {
		return "no script a page loaded is a file of the build directory"
	}
	for _, sc := range stray {
		if u, err := url.Parse(sc.URL); err == nil && matched[u.Scheme+"://"+u.Host] {
			return fmt.Sprintf("the page loaded %s from the origin that serves the build, and the build directory does not hold it", sc.URL)
		}
	}
	return ""
}

// Loads returns the normalised paths of the scripts of the build among the URLs a page loaded, sorted and without repeats.
func (s Snapshot) Loads(urls []string) []string {
	seen := map[string]bool{}
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		if rel, html := s.fileOf(u.Path); rel != "" && !html && IsScript(rel) {
			seen[s.Names[rel]] = true
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// IsScript reports whether a path of a build, normalised or not, names a script a page loads.
func IsScript(p string) bool {
	if i := strings.IndexAny(p, "~#"); i >= 0 {
		p = p[:i]
	}
	return slices.Contains([]string{".js", ".mjs", ".cjs"}, strings.ToLower(path.Ext(p)))
}

func (s Snapshot) fileOf(urlPath string) (rel string, html bool) {
	p := strings.TrimPrefix(path.Clean("/"+urlPath), "/")
	candidates := []string{p}
	if p == "" || strings.HasSuffix(urlPath, "/") {
		candidates = []string{path.Join(p, "index.html")}
	}
	best := ""
	for have := range s.Raw {
		for _, c := range candidates {
			if (have == c || strings.HasSuffix(c, "/"+have)) && len(have) > len(best) {
				best = have
			}
		}
	}
	return best, strings.HasSuffix(strings.ToLower(best), ".html")
}
