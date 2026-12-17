package gitrepo

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

// Branch returns the branch HEAD of the repository holding dir points at, read from its HEAD file, or from git where that cannot be read in process;
// "" on a detached HEAD, outside a repository or when HEAD cannot be read.
func Branch(ctx context.Context, dir string) string {
	loc, err := discover(dir)
	if errors.Is(err, errFallback) {
		out, err := output(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	if err != nil {
		return ""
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
