package playwright

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// PlanSchema is the plan file version.
const PlanSchema = 1

// File is a plan on disk: the plan, its task, the Playwright version and tree it listed, the cache roots, a digest of
// every listed test id and the planning Run name, so a record of an earlier plan counts for no later one.
type File struct {
	Schema  int         `json:"schema"`
	Gate    string      `json:"gate,omitempty"`
	Task    string      `json:"task"`
	Version string      `json:"version,omitempty"`
	Tree    *Tree       `json:"tree,omitempty"`
	Cache   *CacheRoots `json:"cache,omitempty"`
	Suite   string      `json:"suite,omitempty"`
	Config  string      `json:"config,omitempty"`
	Reports []string    `json:"reports,omitempty"`
	Run     string      `json:"run,omitempty"`
	Plan    Plan        `json:"plan"`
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
