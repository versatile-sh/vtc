//go:build unix

package trace

import (
	"os"
	"syscall"
	"time"
)

func readUsage() usage {
	var self, kids syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &self)
	_ = syscall.Getrusage(syscall.RUSAGE_CHILDREN, &kids)
	return usage{
		user: time.Duration(self.Utime.Nano()), sys: time.Duration(self.Stime.Nano()),
		childUser: time.Duration(kids.Utime.Nano()), childSys: time.Duration(kids.Stime.Nano()),
		rssKiB: maxRSSKiB(&self), childRSSKiB: maxRSSKiB(&kids),
	}
}

func childRSSKiB(ps *os.ProcessState) int64 {
	if ru, ok := ps.SysUsage().(*syscall.Rusage); ok {
		return maxRSSKiB(ru)
	}
	return 0
}
