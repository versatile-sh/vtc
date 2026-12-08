//go:build !(linux || darwin)

package app

import "os"

func freeBytes(string) (uint64, bool) { return 0, false }

func canWrite(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.Mode().Perm()&0o200 != 0
}
