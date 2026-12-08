//go:build unix

package gobin

import (
	"io/fs"
	"syscall"
)

type fileID struct {
	dev any
	ino uint64
}

func idOf(fi fs.FileInfo) (fileID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{st.Dev, st.Ino}, true
}
