package playwright

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
)

// PlanSchema is the plan file version.
const PlanSchema = 1

// BuildStamp is the served build a plan was made on: its directory as the step spells it and the digest of its files.
type BuildStamp struct {
	Dir    string `json:"dir"`
	Digest string `json:"digest"`
}

// File is a plan on disk: the plan, the task it came from, the Playwright version that listed it, the tree it listed, the
// roots the result cache keys on and the served build, when the step names one.
type File struct {
	Schema  int         `json:"schema"`
	Gate    string      `json:"gate,omitempty"`
	Task    string      `json:"task"`
	Version string      `json:"version,omitempty"`
	Tree    *Tree       `json:"tree,omitempty"`
	Cache   *CacheRoots `json:"cache,omitempty"`
	Build   *BuildStamp `json:"build,omitempty"`
	Plan    Plan        `json:"plan"`
}

// BuildMoved returns an error when the build under stepDir is missing, unreadable or holds other files than the build the plan was made on.
func (f File) BuildMoved(stepDir string) error {
	if f.Build == nil {
		return nil
	}
	snap, err := cover.ReadBuild(filepath.Join(stepDir, filepath.FromSlash(f.Build.Dir)), f.Build.Dir)
	switch {
	case errors.Is(err, cover.ErrNoBuild):
		return fmt.Errorf("the build directory %s is missing", f.Build.Dir)
	case err != nil:
		return fmt.Errorf("the build directory %s cannot be read: %w", f.Build.Dir, err)
	case snap.Build.Digest != f.Build.Digest:
		return fmt.Errorf("the build in %s changed", f.Build.Dir)
	}
	return nil
}

// Bytes encodes the file as indented JSON ending in a newline.
func (f File) Bytes() ([]byte, error) {
	f.Schema = PlanSchema
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// ParseFile decodes a plan file and checks that its shards are exactly Count, numbered from 1, and name only listed tests.
func ParseFile(data []byte) (File, error) {
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("%w: plan file: %w", ErrInvalidInput, err)
	}
	if f.Schema != PlanSchema {
		return File{}, fmt.Errorf("%w: plan schema %d, want %d", ErrInvalidInput, f.Schema, PlanSchema)
	}
	known := make(map[string]bool, len(f.Plan.Tests))
	for _, t := range f.Plan.Tests {
		known[t.ID] = true
	}
	for i, s := range f.Plan.Shards {
		if s.Index != i+1 || s.Count != len(f.Plan.Shards) {
			return File{}, fmt.Errorf("%w: shard %d is numbered %d of %d", ErrInvalidInput, i+1, s.Index, s.Count)
		}
		for _, id := range s.IDs {
			if !known[id] {
				return File{}, fmt.Errorf("%w: shard %d names %q, which is not listed", ErrInvalidInput, s.Index, id)
			}
		}
	}
	if len(f.Plan.Shards) == 0 {
		return File{}, fmt.Errorf("%w: plan has no shard", ErrInvalidInput)
	}
	return f, nil
}

// PlanID returns a short hash of the plan file bytes, which a shard record carries to say which plan it ran.
func PlanID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}
