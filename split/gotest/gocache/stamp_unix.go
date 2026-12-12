//go:build linux || darwin

package gocache

import (
	"errors"
	"io/fs"
	"os"
	"strconv"
	"syscall"
	"time"
)

// Supported reports whether Stamp can see every change to a file on this system.
const Supported = true

// Stamp describes path as it is now: device, inode, mode, size, modification and change time, of the file a symlink
// leads to and of the path itself; changed is the later change time, which no write can set back.
func Stamp(path string) (stamp string, changed time.Time, ok bool) {
	out := make([]byte, 0, 160)
	for i := range 2 {
		var info fs.FileInfo
		var err error
		if i == 0 {
			info, err = os.Stat(path)
		} else {
			info, err = os.Lstat(path)
		}
		if errors.Is(err, fs.ErrNotExist) {
			out = append(out, "absent;"...)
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
		out = appendInteger(out, st.Dev)
		out = append(out, ' ')
		out = appendInteger(out, st.Ino)
		out = append(out, ' ')
		out = strconv.AppendUint(out, uint64(info.Mode()), 8)
		out = append(out, ' ')
		out = strconv.AppendInt(out, info.Size(), 10)
		out = append(out, ' ')
		out = strconv.AppendInt(out, mtime.UnixNano(), 10)
		out = append(out, ' ')
		out = strconv.AppendInt(out, ctime.UnixNano(), 10)
		out = append(out, ';')
	}
	return string(out), changed, true
}

func appendInteger[T ~int32 | ~int64 | ~uint32 | ~uint64](out []byte, v T) []byte {
	if v < 0 {
		return strconv.AppendInt(out, int64(v), 10)
	}
	return strconv.AppendUint(out, uint64(v), 10)
}
