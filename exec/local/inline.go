package local

import (
	"context"
	"io"
	"sync/atomic"
)

// Call is one step command that an Inliner may run inside this process; Results is the file a stdout redirect names.
type Call struct {
	Dir     string
	Env     []string
	Command string
	Log     io.Writer
	Results string
}

// Inliner runs call in this process and returns its exit code; handled is false when the command must go through the shell.
type Inliner func(ctx context.Context, call Call) (code int, handled bool)

var active atomic.Int32
