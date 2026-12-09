package jest

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Owns reports, for a unit of a cut file, whether a test of the file is that group's: a names group owns its names
// and the rest group every name no other group of the file owns; it is nil for a whole file.
func (p Plan) Owns(u Unit) func(name string) bool {
	if u.Pattern == "" {
		return nil
	}
	mine := make(map[string]bool, len(u.Tests))
	for _, n := range u.Tests {
		mine[n] = true
	}
	if !strings.HasPrefix(u.Pattern, "^(?!") {
		return func(name string) bool { return mine[name] }
	}
	others := map[string]bool{}
	for _, n := range p.Cut[u.File] {
		if !mine[n] {
			others[n] = true
		}
	}
	return func(name string) bool { return !others[name] }
}

// TrimReport drops from the --json report of a cut group the pending and todo tests it does not own, which Jest
// lists for every name its pattern filtered out, and lowers the report's pending, todo and total counts to match.
func TrimReport(raw []byte, owns func(name string) bool) ([]byte, error) {
	start := strings.IndexByte(string(raw), '{')
	if start < 0 {
		return nil, fmt.Errorf("%w: jest json report", ErrInvalidInput)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw[start:], &top); err != nil {
		return nil, fmt.Errorf("%w: jest json report: %w", ErrInvalidInput, err)
	}
	var files []map[string]json.RawMessage
	if err := json.Unmarshal(top["testResults"], &files); err != nil {
		return nil, fmt.Errorf("%w: jest json report: %w", ErrInvalidInput, err)
	}
	var pending, todo int64
	for _, f := range files {
		var tests []json.RawMessage
		if err := json.Unmarshal(f["assertionResults"], &tests); err != nil {
			return nil, fmt.Errorf("%w: jest json report: %w", ErrInvalidInput, err)
		}
		kept := make([]json.RawMessage, 0, len(tests))
		for _, t := range tests {
			var a struct {
				FullName string `json:"fullName"`
				Status   string `json:"status"`
			}
			if err := json.Unmarshal(t, &a); err != nil {
				return nil, fmt.Errorf("%w: jest json report: %w", ErrInvalidInput, err)
			}
			if owns(a.FullName) || (a.Status != StatusPending && a.Status != StatusTodo) {
				kept = append(kept, t)
				continue
			}
			if a.Status == StatusTodo {
				todo++
			} else {
				pending++
			}
		}
		encoded, err := json.Marshal(kept)
		if err != nil {
			return nil, err
		}
		f["assertionResults"] = encoded
	}
	encoded, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	top["testResults"] = encoded
	for key, n := range map[string]int64{"numPendingTests": pending, "numTodoTests": todo, "numTotalTests": pending + todo} {
		var v int64
		if raw, ok := top[key]; ok && json.Unmarshal(raw, &v) == nil {
			if top[key], err = json.Marshal(v - n); err != nil {
				return nil, err
			}
		}
	}
	return json.Marshal(top)
}
