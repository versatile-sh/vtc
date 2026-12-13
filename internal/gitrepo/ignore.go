package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/trace"
)

const notIgnored = 1

// Ignored returns the paths, relative to dir and slash-separated, that git ignores; a tracked path is never ignored.
func (Repo) Ignored(ctx context.Context, dir string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	cmd := exec.CommandContext(ctx, "git", "check-ignore", "--stdin", "-z")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	return nulList(ctx, cmd, "git check-ignore")
}

// Untracked returns the untracked files git does not ignore, relative to dir and slash-separated; .shinsoku is left out.
func (Repo) Untracked(ctx context.Context, dir string) ([]string, error) {
	cmd := neutralGit(ctx, dir, "ls-files", "-z", "--others", "--exclude-standard")
	paths, err := nulList(ctx, cmd, "git ls-files --others")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(paths, func(p string) bool { return skippedState(p, "") }), nil
}

// IgnoredTree returns the ignored untracked paths under dir, relative to it; a wholly ignored directory ends in a slash.
func (Repo) IgnoredTree(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	cmd.Dir = dir
	return nulList(ctx, cmd, "git ls-files --ignored")
}

func nulList(ctx context.Context, cmd *exec.Cmd, what string) ([]string, error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := trace.Output(ctx, cmd)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == notIgnored && len(out) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", what, err, strings.TrimSpace(stderr.String()))
	}
	var paths []string
	for p := range strings.SplitSeq(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}
