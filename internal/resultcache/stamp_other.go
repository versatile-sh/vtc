//go:build !linux

package resultcache

import "io/fs"

func stampOf(fs.FileInfo) string { return "" }
