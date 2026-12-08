//go:build unix

package app

import (
	"os"
	"syscall"
)

func detach(attr *os.ProcAttr) {
	attr.Sys = &syscall.SysProcAttr{Setsid: true}
}
