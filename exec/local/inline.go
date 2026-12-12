package local

import (
	"context"
	"io"
	"os"
	"sync/atomic"
)

// Call is one step command an Inliner may run in this process; Hold keeps the TMPDIR slot lock until the step is over.
type Call struct {
	Dir     string
	Env     []string
	Command string
	Log     io.Writer
	Results string
	Hold    *os.File
}

// Inliner runs call in this process and returns its exit code; handled is false when the command must go through the shell.
type Inliner func(ctx context.Context, call Call) (code int, handled bool)

var active atomic.Int32
