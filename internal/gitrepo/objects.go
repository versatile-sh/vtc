package gitrepo

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type store struct {
	gitDir, common string
	f              format
	packs          []packIndex
}

type packIndex struct {
	name  string
	data  []byte
	count int
}

func (s *store) resolveHead() ([]byte, error) {
	data, err := readFile(filepath.Join(s.gitDir, "HEAD"))
	if err != nil {
		return nil, fallback("HEAD cannot be read")
	}
	value := strings.TrimRight(string(data), "\n")
	packed, err := s.packedRefs()
	if err != nil {
		return nil, err
	}
	for range 5 {
		ref, symbolic := strings.CutPrefix(value, "ref: ")
		if !symbolic {
			return s.oid(value)
		}
		if !strings.HasPrefix(ref, "refs/") || strings.Contains(ref, "..") {
			return nil, fallback("HEAD points to %q", ref)
		}
		dir := s.common
		for _, own := range []string{"refs/bisect/", "refs/worktree/", "refs/rewritten/"} {
			if strings.HasPrefix(ref, own) {
				dir = s.gitDir
			}
		}
		loose, err := readFile(filepath.Join(dir, filepath.FromSlash(ref)))
		switch {
		case err == nil:
			value = strings.TrimRight(string(loose), "\n")
		case errors.Is(err, fs.ErrNotExist):
			sha, ok := packed[ref]
			if !ok {
				return nil, fallback("HEAD has no commit yet")
			}
			value = sha
		default:
			return nil, fallback("the ref %s cannot be read", ref)
		}
	}
	return nil, fallback("HEAD is a chain of symbolic refs")
}

func (s *store) oid(value string) ([]byte, error) {
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != s.f.size {
		return nil, fallback("HEAD resolves to %q, not a %s id", value, s.f.name)
	}
	return raw, nil
}

func (s *store) packedRefs() (map[string]string, error) {
	refs := map[string]string{}
	if entries, err := os.ReadDir(filepath.Join(s.common, "refs", "replace")); err == nil && len(entries) > 0 {
		return nil, fallback("the repository has replace refs")
	}
	data, err := readFile(filepath.Join(s.common, "packed-refs"))
	if errors.Is(err, fs.ErrNotExist) {
		return refs, nil
	}
	if err != nil {
		return nil, fallback("packed-refs cannot be read")
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		sha, ref, ok := strings.Cut(line, " ")
		if !ok {
			return nil, fallback("packed-refs has a line it cannot parse")
		}
		if strings.HasPrefix(ref, "refs/replace/") {
			return nil, fallback("the repository has replace refs")
		}
		refs[ref] = sha
	}
	return refs, nil
}

func (s *store) objectsDir() string {
	return filepath.Join(s.common, "objects")
}

func (s *store) loadPacks() error {
	dir := filepath.Join(s.objectsDir(), "pack")
	for _, name := range []string{filepath.Join(s.objectsDir(), "info", "alternates"), filepath.Join(dir, "multi-pack-index"), filepath.Join(dir, "multi-pack-index.d")} {
		if _, err := os.Lstat(name); err == nil {
			return fallback("the object store has %s", filepath.Base(name))
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fallback("the pack folder cannot be read")
	}
	for _, e := range entries {
		base, ok := strings.CutSuffix(e.Name(), ".idx")
		if !ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, base+".pack")); err != nil {
			continue
		}
		data, err := readFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return fallback("the pack index %s cannot be read", e.Name())
		}
		if len(data) < 8+256*4 || !bytes.Equal(data[:8], []byte{0xff, 't', 'O', 'c', 0, 0, 0, 2}) {
			return fallback("the pack index %s is not version 2", e.Name())
		}
		count := int(binary.BigEndian.Uint32(data[8+255*4:]))
		if len(data) < 8+256*4+count*(s.f.size+8)+2*s.f.size {
			return fallback("the pack index %s is truncated", e.Name())
		}
		s.packs = append(s.packs, packIndex{name: filepath.Join(dir, base+".pack"), data: data, count: count})
	}
	return nil
}

func (p packIndex) id(i int, size int) []byte {
	at := 8 + 256*4 + i*size
	return p.data[at : at+size]
}

func (p packIndex) search(oid []byte, size int) (int, bool) {
	i := sort.Search(p.count, func(i int) bool { return bytes.Compare(p.id(i, size), oid) >= 0 })
	return i, i < p.count && bytes.Equal(p.id(i, size), oid)
}

func (p packIndex) offset(i int, size int) (int64, bool) {
	at := 8 + 256*4 + p.count*(size+4) + i*4
	off := binary.BigEndian.Uint32(p.data[at:])
	if off&0x80000000 == 0 {
		return int64(off), true
	}
	big := 8 + 256*4 + p.count*(size+8) + int(off&0x7fffffff)*8
	if big+8 > len(p.data)-2*size {
		return 0, false
	}
	v := binary.BigEndian.Uint64(p.data[big:])
	if v > math.MaxInt64 {
		return 0, false
	}
	return int64(v), true
}

func (s *store) commitTree(oid []byte) ([]byte, error) {
	hexID := hex.EncodeToString(oid)
	file, err := openFile(filepath.Join(s.objectsDir(), hexID[:2], hexID[2:]))
	if err == nil {
		defer file.Close()
		return s.treeLine(file, true)
	}
	for _, p := range s.packs {
		i, ok := p.search(oid, s.f.size)
		if !ok {
			continue
		}
		off, ok := p.offset(i, s.f.size)
		if !ok {
			return nil, fallback("a pack offset is out of range")
		}
		pack, err := openFile(p.name)
		if err != nil {
			return nil, fallback("a pack cannot be opened")
		}
		defer pack.Close()
		r := bufio.NewReader(io.NewSectionReader(pack, off, 1<<62))
		b, err := r.ReadByte()
		if err != nil {
			return nil, fallback("a pack entry cannot be read")
		}
		if (b>>4)&7 != 1 {
			return nil, fallback("the commit is stored as a delta")
		}
		for b&0x80 != 0 {
			if b, err = r.ReadByte(); err != nil {
				return nil, fallback("a pack entry cannot be read")
			}
		}
		return s.treeLine(r, false)
	}
	return nil, fallback("the commit object is not found")
}

func (s *store) treeLine(r io.Reader, loose bool) ([]byte, error) {
	z, err := zlib.NewReader(r)
	if err != nil {
		return nil, fallback("an object cannot be inflated")
	}
	defer z.Close()
	head := make([]byte, 128)
	n, err := io.ReadFull(z, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fallback("an object cannot be inflated")
	}
	body := head[:n]
	if loose {
		rest, ok := bytes.CutPrefix(body, []byte("commit "))
		nul := bytes.IndexByte(rest, 0)
		if !ok || nul < 0 {
			return nil, fallback("HEAD is not a commit")
		}
		body = rest[nul+1:]
	}
	hexLen := 2 * s.f.size
	rest, ok := bytes.CutPrefix(body, []byte("tree "))
	if !ok || len(rest) < hexLen+1 || rest[hexLen] != '\n' {
		return nil, fallback("the commit has no tree line")
	}
	raw, err := hex.DecodeString(string(rest[:hexLen]))
	if err != nil {
		return nil, fallback("the commit has a bad tree id")
	}
	return raw, nil
}

func (s *store) abbreviate(oid []byte) (string, error) {
	hexID := hex.EncodeToString(oid)
	count := 0
	for _, p := range s.packs {
		count += p.count
	}
	bits := 0
	for v := count; v > 1; v >>= 1 {
		bits++
	}
	length := max((bits+2)/2, 7)
	if length >= len(hexID) {
		return hexID, nil
	}
	extend := func(other []byte) {
		if common := commonHex(oid, other); common != len(hexID) && common >= length {
			length = common + 1
		}
	}
	for _, p := range s.packs {
		i, found := p.search(oid, s.f.size)
		if !found && i < p.count {
			extend(p.id(i, s.f.size))
		} else if found && i+1 < p.count {
			extend(p.id(i+1, s.f.size))
		}
		if i > 0 {
			extend(p.id(i-1, s.f.size))
		}
	}
	names, err := os.ReadDir(filepath.Join(s.objectsDir(), hexID[:2]))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fallback("a loose object folder cannot be read")
	}
	for _, n := range names {
		other, err := hex.DecodeString(hexID[:2] + n.Name())
		if err != nil || len(other) != s.f.size {
			continue
		}
		extend(other)
	}
	return hexID[:min(length, len(hexID))], nil
}

func commonHex(a, b []byte) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i]>>4 == b[i]>>4 {
				return 2*i + 1
			}
			return 2 * i
		}
	}
	return 2 * len(a)
}
