package otlp

import "syscall"

var (
	errConnRefused error = syscall.Errno(10061)
	errConnReset   error = syscall.Errno(10054)
)
