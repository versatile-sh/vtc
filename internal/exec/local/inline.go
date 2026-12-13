package local

import (
	"context"
	"io"
	"os"
	"sync/atomic"
)

// Call is one step command an Inliner may run in this process; Hold keeps the TMPDIR slot lock until the step is over and
// Group takes the process group of each process the command starts, which are killed when the step ends.
type Call struct {
	Dir     string
	Env     []string
	Command string
	Log     io.Writer
	Results string
	Hold    *os.File
	Group   func(pgid int)
}

// Inliner runs call in this process and returns its exit code; handled is false when the command must go through the shell.
type Inliner func(ctx context.Context, call Call) (code int, handled bool)

var active atomic.Int32
