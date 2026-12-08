//go:build !unix

package gobin

import (
	"os"
	"os/exec"
)

func execute(argv, environ []string) int {
	c := exec.Command(argv[0], argv[1:]...)
	c.Env = environ
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return exitOf(c.Run())
}
