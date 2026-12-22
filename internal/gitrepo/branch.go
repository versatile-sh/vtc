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
		out, err := output(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
		if err != nil {
			return ""
		}
		return branchOf(out)
	}
	if err != nil {
		return ""
	}
	data, err := readFile(filepath.Join(loc.gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	ref, ok := strings.CutPrefix(string(data), "ref: ")
	if !ok {
		return ""
	}
	return branchOf(ref)
}

func branchOf(ref string) string {
	name, ok := strings.CutPrefix(strings.TrimRight(ref, "\r\n"), "refs/heads/")
	if !ok || strings.ContainsAny(name, "\n\r") {
		return ""
	}
	return name
}

// Detached returns the commit HEAD of the repository holding dir is at when it names no branch; "" on a branch and without a commit.
func Detached(ctx context.Context, dir string) string {
	if Branch(ctx, dir) != "" {
		return ""
	}
	return Commit(ctx, dir)
}

// Commit returns the full hash of the commit HEAD of the repository holding dir is at, on a branch or not; "" without one.
func Commit(ctx context.Context, dir string) string {
	out, err := output(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
