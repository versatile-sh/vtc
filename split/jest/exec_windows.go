//go:build windows

package jest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
)

// ExecCommand builds the command for argv in dir, running jest through node on its script so cmd.exe never rewrites the arguments.
func ExecCommand(ctx context.Context, dir string, argv []string) *exec.Cmd {
	args := argv
	if len(args) > 0 && args[0] == "npx" {
		args = args[1:]
	}
	script := filepath.Join(dir, "node_modules", "jest", "bin", "jest.js")
	if len(args) > 0 && args[0] == "jest" {
		if _, err := os.Stat(script); err == nil {
			if node, err := exec.LookPath("node"); err == nil {
				cmd := exec.CommandContext(ctx, node, append([]string{script}, args[1:]...)...)
				cmd.Dir = dir
				return cmd
			}
		}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	return cmd
}
