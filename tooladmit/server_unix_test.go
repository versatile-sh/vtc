//go:build unix

package tooladmit

import (
	"syscall"
	"testing"
)

const compileTool = "/go/pkg/tool/linux_amd64/compile"

func TestAToolHoldsItsAdmissionUntilItsConnectionCloses(t *testing.T) {
	s, err := Listen(1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first, err := admitted(s.Socket(), compileTool)
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan int)
	go func() {
		fd, err := admitted(s.Socket(), compileTool)
		if err != nil {
			fd = -1
		}
		second <- fd
	}()
	waiting(s.gate, 1)
	if err := syscall.Close(first); err != nil {
		t.Fatal(err)
	}
	fd := <-second
	if fd < 0 {
		t.Fatal("the second tool was refused")
	}
	_ = syscall.Close(fd)
	if st := s.Close(); st.Actions != 2 || st.Waited != 1 || st.MostHeld != 1 {
		t.Fatalf("stats %+v, want two compiles, one waiting for the other", st)
	}
}

func TestClosingTheServerLetsWaitingToolsRun(t *testing.T) {
	s, err := Listen(1)
	if err != nil {
		t.Fatal(err)
	}
	first, err := admitted(s.Socket(), compileTool)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(first)
	second := make(chan error)
	go func() {
		fd, err := admitted(s.Socket(), compileTool)
		if err == nil {
			_ = syscall.Close(fd)
		}
		second <- err
	}()
	waiting(s.gate, 1)
	s.Close()
	<-second
}
