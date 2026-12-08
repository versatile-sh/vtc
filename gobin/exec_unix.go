//go:build unix

package gobin

import "syscall"

var replaceProcess = syscall.Exec
