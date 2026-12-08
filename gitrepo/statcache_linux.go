//go:build linux

package gitrepo

import (
	"os"
	"sync"
	"syscall"
	"time"
)

const racyWindow = 2 * time.Second

type stamp struct {
	format string
	size   int64
	mtime  int64
	ctime  int64
	ino    uint64
	dev    uint64
	mode   uint32
}

type cached struct {
	at  stamp
	sha []byte
}

var hashed = struct {
	sync.Mutex
	by map[string]cached
}{by: map[string]cached{}}

func stampOf(format string, fi os.FileInfo) (stamp, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return stamp{}, false
	}
	return stamp{format, st.Size, st.Mtim.Nano(), st.Ctim.Nano(), st.Ino, st.Dev, st.Mode}, true
}

func remembered(file string, at stamp, since time.Time) ([]byte, bool) {
	if since.IsZero() {
		return nil, false
	}
	hashed.Lock()
	c, ok := hashed.by[file]
	hashed.Unlock()
	if !ok || c.at != at || at.mtime > since.Add(-racyWindow).UnixNano() || at.ctime > since.Add(-racyWindow).UnixNano() {
		return nil, false
	}
	return c.sha, true
}

func remember(file string, at stamp, sha []byte) {
	hashed.Lock()
	hashed.by[file] = cached{at, sha}
	hashed.Unlock()
}
