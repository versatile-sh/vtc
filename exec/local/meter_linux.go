package local

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const sampleEvery = 10 * time.Millisecond

type meter struct {
	self, kids syscall.Rusage
	stopc      chan struct{}
	wg         sync.WaitGroup
	peakKiB    int64
}

func startMeter() *meter {
	m := &meter{stopc: make(chan struct{})}
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &m.self)
	_ = syscall.Getrusage(syscall.RUSAGE_CHILDREN, &m.kids)
	m.peakKiB = largestRSSKiB(os.Getpid())
	m.wg.Go(func() {
		tick := time.NewTicker(sampleEvery)
		defer tick.Stop()
		for {
			select {
			case <-m.stopc:
				return
			case <-tick.C:
				m.peakKiB = max(m.peakKiB, largestRSSKiB(os.Getpid()))
			}
		}
	})
	return m
}

func (m *meter) stop() rusage {
	close(m.stopc)
	m.wg.Wait()
	m.peakKiB = max(m.peakKiB, largestRSSKiB(os.Getpid()))
	var self, kids syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &self)
	_ = syscall.Getrusage(syscall.RUSAGE_CHILDREN, &kids)
	user := time.Duration(self.Utime.Nano()-m.self.Utime.Nano()) + time.Duration(kids.Utime.Nano()-m.kids.Utime.Nano())
	sys := time.Duration(self.Stime.Nano()-m.self.Stime.Nano()) + time.Duration(kids.Stime.Nano()-m.kids.Stime.Nano())
	return rusage{user: user, sys: sys, rssKiB: m.peakKiB}
}

const (
	prSetChildSubreaper = 36
	sysPidfdOpen        = 434
)

func subreaper(on uintptr) {
	_, _, _ = syscall.RawSyscall6(syscall.SYS_PRCTL, prSetChildSubreaper, on, 0, 0, 0, 0)
}

func descendants(root int) map[int]bool {
	out := map[int]bool{}
	stack := childrenOf(root)
	for len(stack) > 0 {
		pid := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if out[pid] {
			continue
		}
		out[pid] = true
		stack = append(stack, childrenOf(pid)...)
	}
	return out
}

func parentOf(pid int) int {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	s := string(raw)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+2:])
	if len(fields) < 2 {
		return 0
	}
	ppid, _ := strconv.Atoi(fields[1])
	return ppid
}

var tracksChildren = func() bool {
	fd, _, errno := syscall.Syscall(sysPidfdOpen, uintptr(os.Getpid()), 0, 0)
	if errno != 0 {
		return false
	}
	_ = syscall.Close(int(fd))
	return true
}()

func startedHere() map[int]bool {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return nil
	}
	out := map[int]bool{}
	for _, e := range entries {
		if target, err := os.Readlink("/proc/self/fd/" + e.Name()); err != nil || target != "anon_inode:[pidfd]" {
			continue
		}
		raw, err := os.ReadFile("/proc/self/fdinfo/" + e.Name())
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if rest, ok := strings.CutPrefix(line, "Pid:"); ok {
				if pid, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
					out[pid] = true
				}
			}
		}
	}
	return out
}

func ownedBy(pid int, marker string) bool {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return false
	}
	return slices.Contains(strings.Split(string(raw), "\x00"), marker)
}

func containProcesses(marker string) func() {
	subreaper(1)
	self := os.Getpid()
	before := descendants(self)
	return func() {
		defer subreaper(0)
		for range 5 {
			started := startedHere()
			stray := map[int]bool{}
			for pid := range descendants(self) {
				if !before[pid] && ownedBy(pid, marker) {
					stray[pid] = true
				}
			}
			if tracksChildren {
				for _, pid := range childrenOf(self) {
					if before[pid] || started[pid] {
						continue
					}
					stray[pid] = true
					for sub := range descendants(pid) {
						stray[sub] = true
					}
				}
			}
			if len(stray) == 0 {
				return
			}
			for pid := range stray {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			for pid := range stray {
				if !started[pid] && parentOf(pid) == self {
					_, _ = syscall.Wait4(pid, nil, 0, nil)
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
}

func largestRSSKiB(root int) int64 {
	var largest int64
	stack := []int{root}
	for len(stack) > 0 {
		pid := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		largest = max(largest, residentKiB(pid))
		stack = append(stack, childrenOf(pid)...)
	}
	return largest
}

func residentKiB(pid int) int64 {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return 0
	}
	pages, _ := strconv.ParseInt(fields[1], 10, 64)
	return pages * int64(os.Getpagesize()) / 1024
}

func childrenOf(pid int) []int {
	tasks, err := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/task")
	if err != nil {
		return nil
	}
	var out []int
	for _, t := range tasks {
		raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/task/" + t.Name() + "/children")
		if err != nil {
			continue
		}
		for _, f := range strings.Fields(string(raw)) {
			if c, err := strconv.Atoi(f); err == nil {
				out = append(out, c)
			}
		}
	}
	return out
}
