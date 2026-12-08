//go:build unix

package tooladmit

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

const maxSocketPath = 100

// Server hands out a gate's admissions over a unix socket to the wrapped tools of one go test.
type Server struct {
	gate  *Gate
	ln    *net.UnixListener
	dir   string
	stop  chan struct{}
	once  sync.Once
	mu    sync.Mutex
	conns map[*net.UnixConn]bool
}

// Listen starts a server of slots compile-sized actions on a socket in a new temporary directory.
func Listen(slots int) (*Server, error) {
	dir, err := os.MkdirTemp("", "shinsoku-admit-")
	if err == nil && len(dir) > maxSocketPath-2 {
		_ = os.Remove(dir)
		dir, err = os.MkdirTemp("/tmp", "shinsoku-admit-")
	}
	if err != nil {
		return nil, fmt.Errorf("tool admission socket: %w", err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"})
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("tool admission socket: %w", err)
	}
	s := &Server{gate: NewGate(slots), ln: ln, dir: dir, stop: make(chan struct{}), conns: map[*net.UnixConn]bool{}}
	go s.accept()
	return s, nil
}

// Socket is the path a wrapped tool connects to.
func (s *Server) Socket() string {
	return filepath.Join(s.dir, "s")
}

// Close stops admitting, lets every waiting tool run, removes the socket and returns what the gate admitted.
func (s *Server) Close() Stats {
	s.once.Do(func() { close(s.stop) })
	_ = s.ln.Close()
	s.mu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	_ = os.RemoveAll(s.dir)
	return s.gate.Stats()
}

func (s *Server) accept() {
	for {
		c, err := s.ln.AcceptUnix()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[c] = true
		s.mu.Unlock()
		go s.serve(c)
	}
}

func (s *Server) serve(c *net.UnixConn) {
	defer func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		_ = c.Close()
	}()
	r := bufio.NewReader(c)
	line, err := r.ReadString('\n')
	if err != nil {
		return
	}
	pidText, tool, _ := strings.Cut(strings.TrimSpace(line), " ")
	pid, err := strconv.Atoi(pidText)
	if err != nil || tool == "" {
		return
	}
	release, ok := s.gate.Acquire(s.stop, tool)
	if !ok {
		_, _ = c.Write([]byte("ok\n"))
		return
	}
	if _, err := c.Write([]byte("ok\n")); err != nil {
		release(0)
		return
	}
	done := make(chan struct{})
	peak := make(chan int64, 1)
	go func() { peak <- watch(pid, done) }()
	_, _ = io.Copy(io.Discard, r)
	close(done)
	release(<-peak)
}

// Wrap is the -toolexec program: a gated action waits for admission on socket, then the tool replaces this process and
// keeps the connection, so the admission ends with the tool; on any error the tool runs at once.
func Wrap(socket string, args, environ []string) error {
	if len(args) == 0 {
		return errors.New("tool admission: no tool to run")
	}
	if socket != "" && Gated(args) {
		if fd, err := admitted(socket, args[0]); err != nil && fd >= 0 {
			_ = syscall.Close(fd)
		}
	}
	return syscall.Exec(args[0], args, environ)
}

func admitted(socket, tool string) (int, error) {
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return -1, err
	}
	if err := syscall.Connect(fd, &syscall.SockaddrUnix{Name: socket}); err != nil {
		return fd, err
	}
	if _, err := syscall.Write(fd, []byte(fmt.Sprintf("%d %s\n", os.Getpid(), toolName(tool)))); err != nil {
		return fd, err
	}
	var got []byte
	buf := make([]byte, 8)
	for !strings.HasSuffix(string(got), "\n") {
		n, err := syscall.Read(fd, buf)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return fd, err
		}
		if n == 0 {
			return fd, io.ErrUnexpectedEOF
		}
		got = append(got, buf[:n]...)
	}
	if string(got) != "ok\n" {
		return fd, fmt.Errorf("tool admission: answer %q", got)
	}
	return fd, nil
}
