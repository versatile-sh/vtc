//go:build linux || darwin

package term

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"unsafe"
)

// Available reports whether this platform has the interactive interface.
const Available = true

type winsize struct {
	Row, Col, X, Y uint16
}

func ioctl(fd, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// TTY is a terminal device by file descriptor.
type TTY struct {
	Fd uintptr
}

// IsTerminal reports whether fd is a terminal.
func IsTerminal(fd uintptr) bool {
	var t syscall.Termios
	return ioctl(fd, getAttr, unsafe.Pointer(&t)) == nil
}

// Raw puts the terminal in raw mode: no echo, no line buffering, no signal keys; restore puts back what was there.
func (t TTY) Raw() (func() error, error) {
	var old syscall.Termios
	if err := ioctl(t.Fd, getAttr, unsafe.Pointer(&old)); err != nil {
		return nil, err
	}
	raw := old
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if err := ioctl(t.Fd, setAttr, unsafe.Pointer(&raw)); err != nil {
		return nil, err
	}
	return func() error { return ioctl(t.Fd, setAttr, unsafe.Pointer(&old)) }, nil
}

// Size returns the terminal width and height in cells.
func (t TTY) Size() (int, int, error) {
	var ws winsize
	if err := ioctl(t.Fd, syscall.TIOCGWINSZ, unsafe.Pointer(&ws)); err != nil {
		return 0, 0, err
	}
	return int(ws.Col), int(ws.Row), nil
}

// NotifyResize sends on the returned channel each time the terminal is resized, until ctx ends.
func NotifyResize(ctx context.Context) <-chan struct{} {
	sig := make(chan os.Signal, 1)
	out := make(chan struct{}, 1)
	signal.Notify(sig, syscall.SIGWINCH)
	go func() {
		defer signal.Stop(sig)
		for {
			select {
			case <-ctx.Done():
				return
			case <-sig:
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}
