//go:build unix

package jest

import (
	"context"
	"os/exec"
)

// ExecCommand builds the command for argv in dir, passing every argument through unchanged; argv[0] is npx.
func ExecCommand(ctx context.Context, dir string, argv []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "npx")
	cmd.Args = argv
	cmd.Dir = dir
	return cmd
}
