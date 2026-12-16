//go:build linux || darwin

package gocache

import (
	"errors"
	"io/fs"
	"strconv"
	"syscall"
	"time"
)

// Supported reports whether Stamp can see every change to a file on this system.
const Supported = true

// Stamp describes path as it is now: device, inode, mode, size, modification and change time, of the file a symlink
// leads to and of the path itself; changed is the later change time, which no write can set back.
func Stamp(path string) (stamp string, changed time.Time, ok bool) {
	var scratch [192]byte
	var st syscall.Stat_t
	err := lstat(path, &st)
	if errors.Is(err, fs.ErrNotExist) {
		return "absent;absent;", time.Time{}, true
	}
	if err != nil {
		return "", time.Time{}, false
	}
	out := scratch[:0]
	if st.Mode&syscall.S_IFMT != syscall.S_IFLNK {
		out, changed = appendStat(out, &st, changed)
		out, changed = appendStat(out, &st, changed)
		return string(out), changed, true
	}
	var target syscall.Stat_t
	switch err := stat(path, &target); {
	case errors.Is(err, fs.ErrNotExist):
		out = append(out, "absent;"...)
	case err != nil:
		return "", time.Time{}, false
	default:
		out, changed = appendStat(out, &target, changed)
	}
	out, changed = appendStat(out, &st, changed)
	return string(out), changed, true
}

func appendStat(out []byte, st *syscall.Stat_t, changed time.Time) ([]byte, time.Time) {
	mtime, ctime := modTime(st), changeTime(st)
	if ctime.After(changed) {
		changed = ctime
	}
	out = strconv.AppendUint(out, unsigned(st.Dev), 10)
	out = append(out, ' ')
	out = strconv.AppendUint(out, st.Ino, 10)
	out = append(out, ' ')
	out = strconv.AppendUint(out, uint64(fileMode(st.Mode)), 8)
	out = append(out, ' ')
	out = strconv.AppendInt(out, st.Size, 10)
	out = append(out, ' ')
	out = strconv.AppendInt(out, mtime.UnixNano(), 10)
	out = append(out, ' ')
	out = strconv.AppendInt(out, ctime.UnixNano(), 10)
	return append(out, ';'), changed
}

func lstat(path string, st *syscall.Stat_t) error {
	err := syscall.Lstat(path, st)
	for errors.Is(err, syscall.EINTR) {
		err = syscall.Lstat(path, st)
	}
	return err
}

func stat(path string, st *syscall.Stat_t) error {
	err := syscall.Stat(path, st)
	for errors.Is(err, syscall.EINTR) {
		err = syscall.Stat(path, st)
	}
	return err
}

func unsigned[T ~int32 | ~uint32 | ~uint64](v T) uint64 { return uint64(v) }

func fileMode[T ~uint16 | ~uint32](v T) fs.FileMode {
	m := uint32(v)
	mode := fs.FileMode(m & 0o777)
	switch m & syscall.S_IFMT {
	case syscall.S_IFBLK:
		mode |= fs.ModeDevice
	case syscall.S_IFCHR:
		mode |= fs.ModeDevice | fs.ModeCharDevice
	case syscall.S_IFDIR:
		mode |= fs.ModeDir
	case syscall.S_IFIFO:
		mode |= fs.ModeNamedPipe
	case syscall.S_IFLNK:
		mode |= fs.ModeSymlink
	case syscall.S_IFSOCK:
		mode |= fs.ModeSocket
	}
	if m&syscall.S_ISGID != 0 {
		mode |= fs.ModeSetgid
	}
	if m&syscall.S_ISUID != 0 {
		mode |= fs.ModeSetuid
	}
	if m&syscall.S_ISVTX != 0 {
		mode |= fs.ModeSticky
	}
	return mode
}
