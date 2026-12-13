//go:build !linux && !darwin

package term

import (
	"context"
	"errors"
)

// Available reports whether this platform has the interactive interface.
const Available = false

// ErrUnavailable is returned where the interactive interface does not exist.
var ErrUnavailable = errors.New("the interactive interface is not available on this platform")

// TTY is a terminal device by file descriptor.
type TTY struct {
	Fd uintptr
}

// IsTerminal reports false: this platform has no interactive interface.
func IsTerminal(uintptr) bool { return false }

// Raw fails with ErrUnavailable.
func (TTY) Raw() (func() error, error) { return nil, ErrUnavailable }

// Size fails with ErrUnavailable.
func (TTY) Size() (int, int, error) { return 0, 0, ErrUnavailable }

// NotifyResize returns a channel that never sends.
func NotifyResize(context.Context) <-chan struct{} { return nil }
