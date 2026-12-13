//go:build unix && !linux

package local

import "syscall"

func dieWithGate(*syscall.SysProcAttr) {}
