//go:build windows

package otlp

import "syscall"

var refused = []error{syscall.ECONNREFUSED, syscall.Errno(10061)}
