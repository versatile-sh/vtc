//go:build unix && !darwin

package local

import "syscall"

func maxRSSKiB(ru *syscall.Rusage) int64 { return ru.Maxrss }
