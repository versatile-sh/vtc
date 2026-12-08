//go:build unix

package gobin

import (
	"os"
	"syscall"
)

func execute(argv []string) int {
	_ = syscall.Exec(argv[0], argv, os.Environ())
	return 127
}
