//go:build !unix

package tooladmit

import "errors"

// Wrap is not used off unix, where no step command is given a -toolexec.
func Wrap(string, []string, []string) error {
	return errors.New("tool admission runs on unix only")
}
