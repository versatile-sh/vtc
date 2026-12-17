//go:build !windows

package otlp

import "syscall"

var (
	errConnRefused error = syscall.ECONNREFUSED
	errConnReset   error = syscall.ECONNRESET
)
