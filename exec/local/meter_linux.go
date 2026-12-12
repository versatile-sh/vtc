package local

import (
	"os"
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

const prSetChildSubreaper = 36

func subreaper(on uintptr) {
	_, _, _ = syscall.RawSyscall6(syscall.SYS_PRCTL, prSetChildSubreaper, on, 0, 0, 0, 0)
}

func statOf(pid int) (state byte, ppid, pgid int) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0, 0
	}
	s := string(raw)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+2:])
	if len(fields) < 3 {
		return 0, 0, 0
	}
	ppid, _ = strconv.Atoi(fields[1])
	pgid, _ = strconv.Atoi(fields[2])
	return fields[0][0], ppid, pgid
}

const reapWait = 5 * time.Second

type member struct {
	pid, pgid int
	zombie    bool
}

func membersOf(groups map[int]bool) []member {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []member
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		state, ppid, pgid := statOf(pid)
		if !groups[pgid] || (state == 'Z' && ppid != os.Getpid()) {
			continue
		}
		out = append(out, member{pid, pgid, state == 'Z'})
	}
	return out
}

func containProcesses() (report func(pgid int), end func()) {
	subreaper(1)
	var mu sync.Mutex
	groups := map[int]bool{}
	report = func(pgid int) {
		mu.Lock()
		groups[pgid] = true
		mu.Unlock()
	}
	end = func() {
		defer subreaper(0)
		mu.Lock()
		defer mu.Unlock()
		deadline := time.Now().Add(reapWait)
		for time.Now().Before(deadline) {
			members := membersOf(groups)
			if len(members) == 0 {
				return
			}
			killed := map[int]bool{}
			for _, m := range members {
				if !killed[m.pgid] && !m.zombie {
					killed[m.pgid] = true
					_ = syscall.Kill(-m.pgid, syscall.SIGKILL)
				}
			}
			for _, m := range members {
				if _, ppid, _ := statOf(m.pid); ppid == os.Getpid() {
					_, _ = syscall.Wait4(m.pid, nil, syscall.WNOHANG, nil)
				}
			}
			time.Sleep(time.Millisecond)
		}
	}
	return report, end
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
