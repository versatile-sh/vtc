//go:build unix

package prebuilt

import (
	"os"
	"syscall"
)

var traceSignal os.Signal = syscall.SIGQUIT
