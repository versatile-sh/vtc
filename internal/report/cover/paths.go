package cover

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/versatile-sh/vtc/internal/trace"
)

// MergePaths reads text profiles and coverage directories and merges them.
// Directories are converted with go tool covdata textfmt.
func MergePaths(ctx context.Context, paths []string) (Profile, error) {
	if len(paths) == 0 {
		return Profile{}, ErrNoProfiles
	}
	profiles := make([]Profile, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			return Profile{}, fmt.Errorf("%w: empty path", ErrFormat)
		}
		profile, err := load(ctx, path)
		if err != nil {
			return Profile{}, fmt.Errorf("%s: %w", path, err)
		}
		profiles = append(profiles, profile)
	}
	return Merge(profiles)
}

func load(ctx context.Context, path string) (Profile, error) {
	cleaned := filepath.Clean(path)
	info, err := os.Stat(cleaned)
	if err != nil {
		return Profile{}, err
	}
	if info.IsDir() {
		return readDir(ctx, cleaned)
	}
	return readFile(cleaned)
}

func readFile(path string) (Profile, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return Profile{}, err
	}
	defer f.Close()
	return Parse(f)
}

func readDir(ctx context.Context, dir string) (Profile, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Profile{}, err
	}
	tmp, err := os.MkdirTemp("", "shinsoku-cover-")
	if err != nil {
		return Profile{}, err
	}
	defer os.RemoveAll(tmp)
	if err := os.Symlink(abs, filepath.Join(tmp, "in")); err != nil {
		return Profile{}, err
	}
	cmd := exec.CommandContext(ctx, "go", "tool", "covdata", "textfmt", "-i", "in", "-o", "profile.out")
	cmd.Dir = tmp
	var msg bytes.Buffer
	cmd.Stdout = &msg
	cmd.Stderr = &msg
	if err := trace.Run(ctx, cmd); err != nil {
		if text := strings.TrimSpace(msg.String()); text != "" {
			return Profile{}, fmt.Errorf("go tool covdata textfmt: %w: %s", err, text)
		}
		return Profile{}, fmt.Errorf("go tool covdata textfmt: %w", err)
	}
	f, err := os.Open(filepath.Clean(filepath.Join(tmp, "profile.out")))
	if err != nil {
		return Profile{}, err
	}
	defer f.Close()
	profile, err := Parse(f)
	if err != nil {
		if text := strings.TrimSpace(msg.String()); text != "" {
			return Profile{}, fmt.Errorf("%w: %s", err, text)
		}
		return Profile{}, err
	}
	return profile, nil
}
