//go:build linux || darwin

package gocache

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"
)

// Supported reports whether Stamp can see every change to a file on this system.
const Supported = true

// Stamp describes path as it is now: device, inode, mode, size, modification and change time, of the file a symlink
// leads to and of the path itself; changed is the later change time, which no write can set back.
func Stamp(path string) (stamp string, changed time.Time, ok bool) {
	var out string
	for _, stat := range []func(string) (fs.FileInfo, error){os.Stat, os.Lstat} {
		info, err := stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			out += "absent;"
			continue
		}
		if err != nil {
			return "", time.Time{}, false
		}
		st, isSys := info.Sys().(*syscall.Stat_t)
		if !isSys {
			return "", time.Time{}, false
		}
		mtime, ctime := modTime(st), changeTime(st)
		if ctime.After(changed) {
			changed = ctime
		}
		out += fmt.Sprintf("%d %d %o %d %d %d;", st.Dev, st.Ino, uint32(info.Mode()), info.Size(), mtime.UnixNano(), ctime.UnixNano())
	}
	return out, changed, true
}
