//go:build !unix

package gobin

import (
	"os"
	"os/exec"
)

var replaceProcess = func(path string, argv, environ []string) error {
	c := exec.Command(path, argv[1:]...)
	c.Env, c.Stdin, c.Stdout, c.Stderr = environ, os.Stdin, os.Stdout, os.Stderr
	os.Exit(exitOf(c.Run()))
	return nil
}
