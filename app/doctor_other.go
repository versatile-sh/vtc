//go:build !(linux || darwin)

package app

func freeBytes(string) (uint64, bool) { return 0, false }
