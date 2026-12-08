// Package gitrepo reads the head commit, the dirty flag, the content hash and the changed files of a working tree through the git command line.
package gitrepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

// Repo implements port.Repo with the git found on PATH.
type Repo struct{}

const ignoreState = ":(exclude).shinsoku"

// Head returns the short head commit ("" before the first commit), whether the tree has changes (.shinsoku never counts)
// and the content hash of the tree, outside symlink targets included ("" when it cannot be made); ok is false outside git.
func (r Repo) Head(ctx context.Context, dir string) (schema.Git, bool) {
	if !r.IsRepo(ctx, dir) {
		return schema.Git{}, false
	}
	var out schema.Git
	if head, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--short", "HEAD").Output(); err == nil {
		out.Head = strings.TrimSpace(string(head))
	}
	status, err := neutralGit(ctx, dir, nil, "status", "--porcelain", "--", ":/", ignoreState).Output()
	out.Dirty = err != nil || len(strings.TrimSpace(string(status))) > 0
	if hash, err := tree(ctx, dir, 0); err == nil {
		out.Tree = hash
	}
	return out, true
}

const nestedDepth = 8

var neutral = []string{
	"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.autocrlf=false",
	"-c", "core.safecrlf=false", "-c", "core.symlinks=true", "-c", "core.fileMode=true",
}

func neutralGit(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", slices.Concat([]string{"--no-optional-locks", "-C", dir}, neutral, args)...)
	cmd.Env = env
	return cmd
}

type entry struct {
	mode, sha, path string
	file            string
}

func tree(ctx context.Context, dir string, depth int) (string, error) {
	if depth > nestedDepth {
		return "", fmt.Errorf("repositories nested deeper than %d", nestedDepth)
	}
	top, prefix, objects, err := layout(ctx, dir)
	if err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp("", "shinsoku-tree-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(scratch)
	odb := filepath.Join(scratch, "objects")
	if err := os.Mkdir(odb, 0o700); err != nil {
		return "", err
	}
	env := append(exec.CommandContext(ctx, "git").Environ(), "GIT_INDEX_FILE="+filepath.Join(scratch, "index"), "GIT_OBJECT_DIRECTORY="+odb, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+objects)
	entries, nested, links, err := walk(ctx, top, prefix, scratch)
	if err != nil {
		return "", err
	}
	if err := hashFiles(ctx, top, env, entries); err != nil {
		return "", err
	}
	var info strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&info, "%s %s\t%s\x00", e.mode, e.sha, e.path)
	}
	update := neutralGit(ctx, top, env, "update-index", "-z", "--index-info")
	update.Stdin = strings.NewReader(info.String())
	if out, err := update.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git update-index --index-info in a temporary index: %w: %s", err, strings.TrimSpace(string(out)))
	}
	out, err := neutralGit(ctx, top, env, "write-tree").Output()
	if err != nil {
		return "", fmt.Errorf("git write-tree: %w", err)
	}
	root := strings.TrimSpace(string(out))
	if len(nested) == 0 && len(links) == 0 {
		return root, nil
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "%s\n", root)
	for _, path := range nested {
		hash, err := nestedTree(ctx, path, depth)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(sum, "%s %s\n", hash, path)
	}
	for _, line := range links {
		fmt.Fprintln(sum, line)
	}
	return "nested-" + hex.EncodeToString(sum.Sum(nil)), nil
}

func layout(ctx context.Context, dir string) (top, prefix, objects string, err error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-path", "objects", "--show-prefix").Output()
	if err != nil {
		return "", "", "", fmt.Errorf("git rev-parse: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) < 2 {
		return "", "", "", fmt.Errorf("git rev-parse printed %q", out)
	}
	if len(lines) > 2 {
		prefix = lines[2]
	}
	sparse, _ := exec.CommandContext(ctx, "git", "-C", dir, "config", "--bool", "core.sparseCheckout").Output()
	if strings.TrimSpace(string(sparse)) == "true" {
		return "", "", "", fmt.Errorf("%s is a sparse checkout, whose files outside the cone are not on disk, so its tree cannot be proved", lines[0])
	}
	return lines[0], prefix, lines[1], nil
}

func walk(ctx context.Context, top, prefix, scratch string) (entries []entry, nested, links []string, err error) {
	paths, gitlinks, err := listed(ctx, top)
	if err != nil {
		return nil, nil, nil, err
	}
	state := prefix + ".shinsoku"
	for _, path := range paths {
		if path == state || strings.HasPrefix(path, state+"/") {
			continue
		}
		full := filepath.Join(top, path)
		fi, err := os.Lstat(full)
		switch {
		case err != nil:
			continue
		case fi.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(full)
			if err != nil {
				return nil, nil, nil, err
			}
			file := filepath.Join(scratch, fmt.Sprintf("link-%d", len(entries)))
			if err := os.WriteFile(file, []byte(target), 0o600); err != nil {
				return nil, nil, nil, err
			}
			entries = append(entries, entry{mode: "120000", path: path, file: file})
			line, err := outsideLink(top, path)
			if err != nil {
				return nil, nil, nil, err
			}
			if line != "" {
				links = append(links, line)
			}
		case fi.IsDir():
			sha, tracked := gitlinks[path]
			if isTop(ctx, full) {
				head, err := exec.CommandContext(ctx, "git", "-C", full, "rev-parse", "HEAD").Output()
				if err != nil {
					return nil, nil, nil, fmt.Errorf("the nested repository %s has no commit, so its tree cannot be proved", path)
				}
				sha, tracked = strings.TrimSpace(string(head)), true
			}
			if !tracked {
				continue
			}
			entries = append(entries, entry{mode: "160000", sha: sha, path: path})
			nested = append(nested, full)
		case fi.Mode().IsRegular():
			mode := "100644"
			if fi.Mode().Perm()&0o100 != 0 {
				mode = "100755"
			}
			entries = append(entries, entry{mode: mode, path: path, file: full})
		}
	}
	slices.Sort(links)
	return entries, nested, links, nil
}

func isTop(ctx context.Context, dir string) bool {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	return err == nil && filepath.Clean(strings.TrimSpace(string(out))) == filepath.Clean(dir)
}

func listed(ctx context.Context, top string) ([]string, map[string]string, error) {
	staged, err := neutralGit(ctx, top, nil, "ls-files", "-z", "--stage", "--full-name", "--", ":/").Output()
	if err != nil {
		return nil, nil, fmt.Errorf("git ls-files --stage: %w", err)
	}
	others, err := neutralGit(ctx, top, nil, "ls-files", "-z", "--others", "--exclude-standard", "--full-name", "--", ":/").Output()
	if err != nil {
		return nil, nil, fmt.Errorf("git ls-files --others: %w", err)
	}
	gitlinks := map[string]string{}
	var paths []string
	for line := range strings.SplitSeq(string(staged), "\x00") {
		meta, path, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if fields := strings.Fields(meta); len(fields) == 3 && fields[0] == "160000" {
			gitlinks[path] = fields[1]
		}
		paths = append(paths, path)
	}
	for path := range strings.SplitSeq(string(others), "\x00") {
		if path != "" {
			paths = append(paths, strings.TrimSuffix(path, "/"))
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), gitlinks, nil
}

func hashFiles(ctx context.Context, top string, env []string, entries []entry) error {
	var files []string
	for _, e := range entries {
		if strings.Contains(e.file, "\n") {
			return fmt.Errorf("the path %q holds a newline, so its bytes cannot be hashed", e.path)
		}
		if e.file != "" {
			files = append(files, e.file)
		}
	}
	if len(files) == 0 {
		return nil
	}
	cmd := neutralGit(ctx, top, env, "hash-object", "-w", "--no-filters", "--stdin-paths")
	cmd.Stdin = strings.NewReader(strings.Join(files, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git hash-object --no-filters: %w", err)
	}
	shas := strings.Fields(string(out))
	if len(shas) != len(files) {
		return fmt.Errorf("git hash-object hashed %d of %d files", len(shas), len(files))
	}
	k := 0
	for i := range entries {
		if entries[i].file != "" {
			entries[i].sha = shas[k]
			k++
		}
	}
	return nil
}

func outsideLink(top, path string) (string, error) {
	root, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", err
	}
	target, err := filepath.EvalSymlinks(filepath.Join(top, path))
	if err != nil {
		return "missing " + path, nil
	}
	if rel, err := filepath.Rel(root, target); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("the symlink %s points outside the repository to %s, which is not a regular file, so the tree cannot be proved", path, target)
	}
	f, err := os.Open(target)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("outside %s %s", hex.EncodeToString(sum.Sum(nil)), path), nil
}

func nestedTree(ctx context.Context, path string, depth int) (string, error) {
	var top string
	if out, err := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--show-toplevel").Output(); err == nil {
		top = filepath.Clean(strings.TrimSpace(string(out)))
	}
	if top != filepath.Clean(path) {
		return "unchecked-out", nil
	}
	return tree(ctx, path, depth+1)
}

// AddWorktree checks HEAD of the repository at dir out into a new detached worktree at path.
func (Repo) AddWorktree(ctx context.Context, dir, path string) error {
	return git(ctx, dir, "worktree", "add", "--detach", "--quiet", path, "HEAD")
}

// RemoveWorktree deletes the worktree at path and its administrative files.
func (Repo) RemoveWorktree(ctx context.Context, dir, path string) error {
	return git(ctx, dir, "worktree", "remove", "--force", path)
}

func git(ctx context.Context, dir string, args ...string) error {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Changes lists the files changed between the merge base of since and HEAD, plus staged, unstaged and untracked ones, relative to dir.
// An unknown revision is an error wrapping port.ErrInvalid; a missing merge base leaves the change unknown.
func (Repo) Changes(ctx context.Context, dir, since string) (port.Changes, error) {
	top, err := output(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return port.Changes{}, fmt.Errorf("--since needs a git repository, and %s is not one: %w", dir, port.ErrInvalid)
	}
	top = strings.TrimSpace(top)
	if _, err := output(ctx, dir, "rev-parse", "--verify", "--quiet", since+"^{commit}"); err != nil {
		return port.Changes{}, fmt.Errorf("--since %q is not a commit of this repository (fix: fetch it, or name a branch, tag or commit): %w", since, port.ErrInvalid)
	}
	base, ok := mergeBase(ctx, dir, since)
	if !ok {
		return port.Changes{Unknown: fmt.Sprintf("%s and HEAD have no merge base (a shallow clone or unrelated histories)", since)}, nil
	}
	diff, err := output(ctx, top, "diff", "--name-only", "-z", "--no-renames", "--no-relative", "--no-ext-diff", base, "--")
	if err != nil {
		return port.Changes{}, err
	}
	untracked, err := output(ctx, top, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return port.Changes{}, err
	}
	realTop, err := filepath.EvalSymlinks(top)
	if err != nil {
		return port.Changes{}, err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return port.Changes{}, err
	}
	out := port.Changes{Base: base}
	seen := map[string]bool{}
	for _, p := range append(strings.Split(diff, "\x00"), strings.Split(untracked, "\x00")...) {
		if p == "" {
			continue
		}
		rel, err := filepath.Rel(realDir, filepath.Join(realTop, filepath.FromSlash(p)))
		if err != nil {
			return port.Changes{}, err
		}
		rel = filepath.ToSlash(rel)
		if !seen[rel] {
			seen[rel] = true
			out.Files = append(out.Files, rel)
		}
	}
	slices.Sort(out.Files)
	return out, nil
}

func mergeBase(ctx context.Context, dir, since string) (string, bool) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "merge-base", since, "HEAD").Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func output(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// IsRepo reports whether dir is inside a git working tree.
func (Repo) IsRepo(ctx context.Context, dir string) bool {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// Prefix returns the path of dir relative to the top of its working tree, with a trailing slash, or "" at the top.
func (Repo) Prefix(ctx context.Context, dir string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-prefix").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse --show-prefix: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// DefaultBranch names the branch a change is measured against: the HEAD of origin when it is known, else main, else master.
func (Repo) DefaultBranch(ctx context.Context, dir string) (string, error) {
	if out, err := output(ctx, dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && strings.TrimSpace(out) != "" {
		return strings.TrimSpace(out), nil
	}
	for _, name := range []string{"main", "master"} {
		if _, err := output(ctx, dir, "rev-parse", "--verify", "--quiet", name+"^{commit}"); err == nil {
			return name, nil
		}
	}
	return "", fmt.Errorf("no default branch found: origin/HEAD is not set and there is no main or master (fix: pass --base <rev>): %w", port.ErrInvalid)
}
