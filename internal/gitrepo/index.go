package gitrepo

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"sync"
)

type indexEntry struct {
	path  string
	mode  uint32
	sha   []byte
	ctime [2]uint32
	mtime [2]uint32
	dev   uint32
	ino   uint32
	uid   uint32
	gid   uint32
	size  uint32
}

var builtRoot struct {
	sync.Mutex
	key  string
	root []byte
}

type gitIndex struct {
	entries []indexEntry
	root    []byte
}

func parseIndex(data []byte, f format) (gitIndex, error) {
	if len(data) < 12+f.size || string(data[:4]) != "DIRC" {
		return gitIndex{}, fallback("the index has no header")
	}
	body, sum := data[:len(data)-f.size], data[len(data)-f.size:]
	if !bytes.Equal(sum, make([]byte, f.size)) {
		h := f.new()
		h.Write(body)
		if !bytes.Equal(h.Sum(nil), sum) {
			return gitIndex{}, fallback("the index checksum does not match")
		}
	}
	version := binary.BigEndian.Uint32(body[4:8])
	if version < 2 || version > 4 {
		return gitIndex{}, fallback("index version %d", version)
	}
	count := int(binary.BigEndian.Uint32(body[8:12]))
	ix := gitIndex{entries: make([]indexEntry, 0, count)}
	pos := 12
	prev := ""
	fixed := 40 + f.size + 2
	for range count {
		if pos+fixed > len(body) {
			return gitIndex{}, fallback("the index is truncated")
		}
		b := body[pos:]
		e := indexEntry{
			ctime: [2]uint32{binary.BigEndian.Uint32(b[0:]), binary.BigEndian.Uint32(b[4:])},
			mtime: [2]uint32{binary.BigEndian.Uint32(b[8:]), binary.BigEndian.Uint32(b[12:])},
			dev:   binary.BigEndian.Uint32(b[16:]),
			ino:   binary.BigEndian.Uint32(b[20:]),
			mode:  binary.BigEndian.Uint32(b[24:]),
			uid:   binary.BigEndian.Uint32(b[28:]),
			gid:   binary.BigEndian.Uint32(b[32:]),
			size:  binary.BigEndian.Uint32(b[36:]),
			sha:   b[40 : 40+f.size],
		}
		flags := binary.BigEndian.Uint16(b[40+f.size:])
		n := fixed
		if flags&0x8000 != 0 || flags&0x3000 != 0 {
			return gitIndex{}, fallback("an index entry is unmerged or assumed unchanged")
		}
		if flags&0x4000 != 0 {
			if version < 3 {
				return gitIndex{}, fallback("extended flags in an index of version 2")
			}
			return gitIndex{}, fallback("an index entry has extended flags (skip-worktree or intent-to-add)")
		}
		if version == 4 {
			strip, used := binary.Uvarint(b[n:])
			if used <= 0 || strip > uint64(len(prev)) {
				return gitIndex{}, fallback("a bad path prefix in the index")
			}
			end := bytes.IndexByte(b[n+used:], 0)
			if end < 0 {
				return gitIndex{}, fallback("the index is truncated")
			}
			e.path = prev[:uint64(len(prev))-strip] + string(b[n+used:n+used+end])
			n += used + end + 1
		} else {
			end := bytes.IndexByte(b[n:], 0)
			if end < 0 {
				return gitIndex{}, fallback("the index is truncated")
			}
			e.path = string(b[n : n+end])
			n = (n + end + 8) &^ 7
		}
		switch e.mode {
		case 0o100644, 0o100755, 0o120000:
		default:
			return gitIndex{}, fallback("the index holds %s with mode %o", e.path, e.mode)
		}
		ix.entries = append(ix.entries, e)
		prev = e.path
		pos += n
	}
	for pos+8 <= len(body) {
		sig := string(body[pos : pos+4])
		size := int(binary.BigEndian.Uint32(body[pos+4:]))
		if pos+8+size > len(body) {
			return gitIndex{}, fallback("an index extension is truncated")
		}
		ext := body[pos+8 : pos+8+size]
		switch {
		case sig == "TREE":
			if root, n := rootTree(ext, f); n == len(ix.entries) {
				ix.root = root
			}
		case sig[0] >= 'A' && sig[0] <= 'Z':
		default:
			return gitIndex{}, fallback("the index extension %q is required and not read here", sig)
		}
		pos += 8 + size
	}
	if pos != len(body) {
		return gitIndex{}, fallback("the index has trailing bytes")
	}
	if ix.root == nil {
		ix.root = ix.builtTree(f, sum)
	}
	return ix, nil
}

func (ix gitIndex) builtTree(f format, sum []byte) []byte {
	if bytes.Equal(sum, make([]byte, f.size)) {
		return ix.tree(f)
	}
	key := f.name + string(sum)
	builtRoot.Lock()
	defer builtRoot.Unlock()
	if builtRoot.key != key {
		builtRoot.key, builtRoot.root = key, ix.tree(f)
	}
	return builtRoot.root
}

func (ix gitIndex) tree(f format) []byte {
	entries := make([]entry, len(ix.entries))
	for i, e := range ix.entries {
		entries[i] = entry{mode: strconv.FormatUint(uint64(e.mode), 8), path: e.path, sha: e.sha}
	}
	return writeTree(f, entries)
}

func (ix gitIndex) holds(dir string) bool {
	return slices.ContainsFunc(ix.entries, func(e indexEntry) bool { return e.path == dir || strings.HasPrefix(e.path, dir+"/") })
}

func rootTree(ext []byte, f format) ([]byte, int) {
	if bytes.IndexByte(ext, 0) != 0 {
		return nil, -1
	}
	nl := bytes.IndexByte(ext, '\n')
	if nl < 0 {
		return nil, -1
	}
	counts := bytes.Fields(ext[1:nl])
	if len(counts) != 2 {
		return nil, -1
	}
	n, err := strconv.Atoi(string(counts[0]))
	if err != nil || n < 0 || len(ext) < nl+1+f.size {
		return nil, -1
	}
	return ext[nl+1 : nl+1+f.size], n
}
