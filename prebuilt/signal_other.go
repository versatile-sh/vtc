//go:build !unix

package prebuilt

import "os"

var traceSignal os.Signal
