package term

import "syscall"

const (
	getAttr = syscall.TIOCGETA
	setAttr = syscall.TIOCSETA
)
