//go:build !linux

package jsgraph

import "os"

type stamp struct {
	Size  int64
	Mtime int64
	Ctime int64
}

func stampOf(os.FileInfo) (stamp, bool) { return stamp{}, false }
