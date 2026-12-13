//go:build unix && !darwin

package trace

import "syscall"

func maxRSSKiB(ru *syscall.Rusage) int64 { return ru.Maxrss }
