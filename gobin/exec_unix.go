//go:build unix

package gobin

import "syscall"

func execute(argv, environ []string) int {
	_ = syscall.Exec(argv[0], argv, environ)
	return 127
}
