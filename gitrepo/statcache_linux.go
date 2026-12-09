//go:build linux

package gitrepo

import (
	"os"
	"sync"
	"syscall"
	"time"
)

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
	at    stamp
	sha   []byte
	since time.Time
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

func remembered(file string, at stamp) ([]byte, bool) {
	hashed.Lock()
	c, ok := hashed.by[file]
	hashed.Unlock()
	if !ok || c.at != at {
		return nil, false
	}
	limit := c.since.Add(-racyWindow).UnixNano()
	if at.mtime > limit || at.ctime > limit {
		return nil, false
	}
	return c.sha, true
}

func remember(file string, at stamp, sha []byte, since time.Time) {
	if since.IsZero() {
		return
	}
	hashed.Lock()
	hashed.by[file] = cached{at, sha, since}
	hashed.Unlock()
}
