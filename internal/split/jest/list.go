package jest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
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
	files, _, repeats, err := resolveFiles(dir, paths)
	if err == nil && len(repeats) > 0 {
		return nil, fmt.Errorf("%w: file %s listed twice", ErrInvalidInput, slices.Sorted(maps.Keys(repeats))[0])
	}
	return files, err
}

func resolveFiles(dir string, paths []string) ([]File, map[string]string, map[string]int, error) {
	abs, err := roots(dir)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	files := make([]File, 0, len(paths))
	given := make(map[string]string, len(paths))
	repeats := map[string]int{}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("listed test file: %w", err)
		}
		rel := relative(abs, p)
		if _, ok := given[rel]; ok {
			repeats[rel] = max(repeats[rel], 1) + 1
			continue
		}
		given[rel] = p
		files = append(files, File{Path: rel, Size: info.Size()})
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return files, given, repeats, nil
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

func roots(dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil && real != abs {
		return []string{abs, real}, nil
	}
	return []string{abs}, nil
}

func relative(dirs []string, p string) string {
	orig := p
	if p != "" && !filepath.IsAbs(p) && !os.IsPathSeparator(p[0]) && len(dirs) > 0 {
		p = filepath.Join(dirs[0], p)
	}
	cands := []string{p}
	if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
		cands = append(cands, real)
	}
	for _, c := range cands {
		for _, d := range dirs {
			rel, err := filepath.Rel(d, c)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.ToSlash(orig)
}
