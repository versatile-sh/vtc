package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// RecordSchema is the version of a shard record.
const RecordSchema = 1

// Record is what one shard left beside its results: the plan and listing it ran, how its command ended and a digest of its results; Empty
// marks a shard with no spec. Attempt, Commit and Tree, the hash of a tree with uncommitted changes, let a later attempt build on it.
type Record struct {
	Schema        int    `json:"schema"`
	Plan          string `json:"plan"`
	Run           string `json:"run"`
	Task          string `json:"task"`
	Splitter      string `json:"splitter"`
	RunnerVersion string `json:"runner_version"`
	Shard         int    `json:"shard"`
	Of            int    `json:"of"`
	ListingDigest string `json:"listing_digest"`
	ExitCode      int    `json:"exit_code"`
	WallMS        int64  `json:"wall_ms"`
	Empty         bool   `json:"empty"`
	ResultsSHA256 string `json:"results_sha256"`
	Attempt       int    `json:"attempt,omitempty"`
	Commit        string `json:"commit,omitempty"`
	Tree          string `json:"tree,omitempty"`
}

// Bytes encodes the record as indented JSON ending in a newline.
func (r Record) Bytes() ([]byte, error) {
	r.Schema = RecordSchema
	return encode(r)
}

// ParseRecord decodes a shard record of this version.
func ParseRecord(data []byte) (Record, error) {
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return Record{}, refuse("a shard record that is not JSON: "+err.Error(), "run the shard again")
	}
	if r.Schema != RecordSchema {
		return Record{}, refuse(fmt.Sprintf("a shard record of schema %d", r.Schema), "use one build of vtc for every shard and the check")
	}
	return r, nil
}

// SHA256 is the digest of a results file as its record carries it.
func SHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
