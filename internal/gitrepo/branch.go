package gitrepo

import (
	"context"
	"path/filepath"
	"strings"
)

// Branch returns the branch HEAD of the repository holding dir points at, read in process where vtc can find the repository
// so and from git symbolic-ref elsewhere; "" on a detached HEAD, outside a repository or when HEAD cannot be read.
func Branch(ctx context.Context, dir string) string {
	loc, err := discover(dir)
	if err != nil {
		return branchFromGit(ctx, dir)
	}
	data, err := readFile(filepath.Join(loc.gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	name, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "ref: refs/heads/")
	if !ok || strings.ContainsAny(name, "\n\r") {
		return ""
	}
	return name
}
