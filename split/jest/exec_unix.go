//go:build unix

package jest

import (
	"context"
	"os/exec"
)

// ExecCommand builds the command for argv in dir, passing every argument through unchanged.
func ExecCommand(ctx context.Context, dir string, argv []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	return cmd
}
