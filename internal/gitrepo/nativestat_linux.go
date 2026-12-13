//go:build linux

package gitrepo

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const statSupported = true

var errNotDir = syscall.ENOTDIR

type rawStatT struct{ st *syscall.Stat_t }

func rawStat(fi fs.FileInfo) (rawStatT, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return rawStatT{st}, ok
}

func (r rawStatT) matches(e indexEntry) bool {
	s := r.st
	const low = 0xffffffff
	return s != nil && s.Size >= 0 && s.Size&low == int64(e.size) &&
		s.Mtim.Sec&low == int64(e.mtime[0]) && s.Mtim.Nsec == int64(e.mtime[1]) &&
		s.Ctim.Sec&low == int64(e.ctime[0]) && s.Ctim.Nsec == int64(e.ctime[1]) &&
		s.Ino&low == uint64(e.ino) && s.Dev&low == uint64(e.dev) && s.Uid == e.uid && s.Gid == e.gid
}

func (r rawStatT) mtimeTime() time.Time {
	return time.Unix(r.st.Mtim.Sec, r.st.Mtim.Nsec)
}

func (r rawStatT) ctimeTime() time.Time {
	return time.Unix(r.st.Ctim.Sec, r.st.Ctim.Nsec)
}

func deviceOf(p string) (uint64, bool) {
	fi, err := os.Stat(filepath.Clean(p))
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Dev, true
}

func ownedByMe(p string) bool {
	fi, err := os.Lstat(filepath.Clean(p))
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
