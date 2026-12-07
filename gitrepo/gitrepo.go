// Package gitrepo reads the head commit and the dirty flag of a working tree through the git command line.
package gitrepo

import (
	"context"
	"os/exec"
	"strings"

	"github.com/versatile-sh/gate-engine/schema"
)

// Repo implements port.Repo with the git found on PATH.
type Repo struct{}

// Head returns the short head commit and whether the tree has changes; ok is false outside a repository or without git.
func (Repo) Head(ctx context.Context, dir string) (schema.Git, bool) {
	head, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return schema.Git{}, false
	}
	status, err := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain").Output()
	if err != nil {
		return schema.Git{}, false
	}
	return schema.Git{Head: strings.TrimSpace(string(head)), Dirty: len(strings.TrimSpace(string(status))) > 0}, true
}

// IsRepo reports whether dir is inside a git working tree.
func (Repo) IsRepo(ctx context.Context, dir string) bool {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}
