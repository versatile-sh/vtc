package spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/versatile-sh/vtc/internal/balance"
)

// PlanSchema is the version of the plan file.
const PlanSchema = 1

// Plan is the plan file every shard and the check read: the step, its options, the listing it saw and the specs of each shard.
// Run names one planning, so a record of an earlier plan never counts for a later one.
type Plan struct {
	Schema        int                 `json:"schema"`
	Splitter      string              `json:"splitter"`
	Gate          string              `json:"gate"`
	Task          string              `json:"task"`
	Dir           string              `json:"dir"`
	Run           string              `json:"run"`
	VTC           string              `json:"vtc"`
	Options       map[string][]string `json:"options"`
	ListingDigest string              `json:"listing_digest"`
	Specs         []PlannedSpec       `json:"specs"`
	OverheadMS    int64               `json:"overhead_ms"`
	Method        string              `json:"method"`
	Balanced      bool                `json:"balanced"`
	Notes         []string            `json:"notes"`
	Shards        []PlannedShard      `json:"shards"`
}

const planAgain = "plan again with vtc spec plan, and pass the file to every shard unchanged"

// Listed returns every spec of the plan, in path order.
func (p Plan) Listed() []string {
	out := make([]string, len(p.Specs))
	for i, s := range p.Specs {
		out[i] = s.Path
	}
	return out
}

// Unit is what the specs of the plan are, UnitFile or UnitName.
func (p Plan) Unit() string {
	if slices.Equal(p.Options["unit"], []string{UnitName}) {
		return UnitName
	}
	return UnitFile
}

// Bytes encodes the plan as indented JSON ending in a newline.
func (p Plan) Bytes() ([]byte, error) {
	p.Schema = PlanSchema
	return encode(p)
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// ParsePlan decodes a plan file and refuses one whose shards do not hold every listed spec exactly once.
func ParsePlan(data []byte) (Plan, error) {
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return Plan{}, refuse("a plan file that is not JSON: "+err.Error(), planAgain)
	}
	if p.Schema != PlanSchema || (p.Splitter != Name && p.Splitter != Cypress) {
		return Plan{}, refuse(fmt.Sprintf("a plan file of schema %d by %q", p.Schema, p.Splitter), planAgain)
	}
	if p.Run == "" || len(p.Shards) == 0 || len(p.Specs) == 0 {
		return Plan{}, refuse("a plan file with no run, spec or shard", planAgain)
	}
	files := make([]File, len(p.Specs))
	for i, s := range p.Specs {
		files[i] = File{Path: s.Path}
	}
	if Digest(files) != p.ListingDigest {
		return Plan{}, refuse("a plan file whose specs are not the ones it listed", planAgain)
	}
	for i, s := range p.Shards {
		if s.Index != i {
			return Plan{}, refuse(fmt.Sprintf("a plan file whose shard %d is numbered %d", i, s.Index), planAgain)
		}
	}
	if err := CheckShards(files, p.Shards); err != nil {
		return Plan{}, fmt.Errorf("%w (fix: %s)", err, planAgain)
	}
	return p, nil
}

// PlanID is the short hash of the bytes of a plan file that each shard record carries.
func PlanID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// CheckShards fails, wrapping balance.ErrIncomplete, unless every listed spec is in exactly one shard and no other is in any.
func CheckShards(listed []File, shards []PlannedShard) error {
	ran := make([][]string, len(shards))
	for i, s := range shards {
		ran[i] = s.Specs
	}
	return CheckRan(Paths(listed), ran)
}

// CheckRan fails, wrapping balance.ErrIncomplete, unless every planned spec is once in what the shards ran and nothing else is.
func CheckRan(planned []string, ran [][]string) error {
	units := make([]balance.Unit, len(planned))
	for i, p := range planned {
		units[i] = balance.Unit{ID: p}
	}
	shards := make([]balance.Shard, len(ran))
	for i, ids := range ran {
		shards[i] = balance.Shard{IDs: ids}
	}
	return balance.Verify(units, shards)
}
