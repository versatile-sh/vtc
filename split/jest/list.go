package jest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// File is one test file: its path as the plan names it and its size in bytes.
type File struct {
	Path string
	Size int64
}

// Tests lists and plans a Jest suite through an injected Runner.
type Tests struct {
	run Runner
}

// New returns a Tests that runs Jest through r.
func New(r Runner) (*Tests, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil runner", ErrInvalidInput)
	}
	return &Tests{run: r}, nil
}

// List runs npx jest --listTests --json with the user's flags and returns the test files, sorted by path.
// Paths are slash-separated and relative to dir when they lie under it; a file outside dir keeps its absolute path.
func (t *Tests) List(ctx context.Context, dir string, args []string) ([]File, error) {
	if dir == "" {
		return nil, fmt.Errorf("%w: empty directory", ErrInvalidInput)
	}
	if err := checkArgs(args); err != nil {
		return nil, err
	}
	argv := append([]string{"jest", "--listTests", "--json"}, args...)
	out, err := t.run.Run(ctx, dir, "npx", argv...)
	if err != nil {
		return nil, err
	}
	paths, err := decodeList(out)
	if err != nil {
		return nil, err
	}
	root, err := resolveDir(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	files := make([]File, 0, len(paths))
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("listed test file: %w", err)
		}
		files = append(files, File{Path: relative(root, p), Size: info.Size()})
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	for i := 1; i < len(files); i++ {
		if files[i].Path == files[i-1].Path {
			return nil, fmt.Errorf("%w: file %s listed twice", ErrInvalidInput, files[i].Path)
		}
	}
	return files, nil
}

func decodeList(raw []byte) ([]string, error) {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '[' || (i > 0 && raw[i-1] != '\n') {
			continue
		}
		var paths []string
		if err := json.NewDecoder(bytes.NewReader(raw[i:])).Decode(&paths); err == nil {
			return paths, nil
		}
	}
	return nil, fmt.Errorf("%w: jest --listTests json", ErrInvalidInput)
}

type dirRoot struct {
	given    string
	resolved string
}

func resolveDir(dir string) (dirRoot, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dirRoot{}, err
	}
	root := dirRoot{given: abs, resolved: abs}
	if d, err := filepath.EvalSymlinks(abs); err == nil {
		root.resolved = d
	}
	return root, nil
}

func relative(root dirRoot, p string) string {
	if rel, ok := beneath(root.given, p); ok {
		return rel
	}
	if root.resolved != root.given {
		if rel, ok := beneath(root.resolved, p); ok {
			return rel
		}
	}
	if !filepath.IsAbs(p) && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, `\`) {
		joined := filepath.Join(root.given, p)
		if rel, ok := beneath(root.resolved, joined); ok {
			return rel
		}
		if rel, ok := beneath(root.given, joined); ok {
			return rel
		}
	}
	return filepath.ToSlash(p)
}

func beneath(dir, p string) (string, bool) {
	rel, err := filepath.Rel(dir, p)
	if err != nil || climbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func climbs(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, `..\`)
}
