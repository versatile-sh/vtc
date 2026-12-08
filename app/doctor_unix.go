//go:build linux || darwin

package app

import "syscall"

func freeBytes(dir string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil || st.Bsize <= 0 {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}

func canWrite(dir string) bool {
	return syscall.Access(dir, 0x2) == nil
}
