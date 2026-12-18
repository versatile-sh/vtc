package sim

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/versatile-sh/vtc/internal/trace"
)

const module = "module github.com/versatile-sh/vtc\n"

// Root finds the vtc repository that holds dir, walking up to its go.mod.
func Root(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for d := dir; ; d = filepath.Dir(d) {
		if b, err := os.ReadFile(filepath.Join(d, "go.mod")); err == nil && bytes.HasPrefix(b, []byte(module)) {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("%s is not inside the vtc repository", dir)
		}
	}
}

// Scenarios is the folder of the scenario files in the repository at root.
func Scenarios(root string) string { return filepath.Join(root, "testdata", "scenarios") }

// BuildVTC builds ./cmd/vtc of the repository at root into dir and returns the binary's path.
func BuildVTC(ctx context.Context, root, dir string) (string, error) {
	bin := filepath.Join(dir, "vtc")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/vtc")
	cmd.Dir = root
	if out, err := trace.CombinedOutput(ctx, cmd); err != nil {
		return "", fmt.Errorf("go build ./cmd/vtc: %w: %s", err, bytes.TrimSpace(out))
	}
	return bin, nil
}
