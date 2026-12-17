package app

import (
	"encoding/json"
	"maps"

	"github.com/versatile-sh/vtc/internal/split/jest"
)

func jestCleanKeys(root string, keys map[string]string, report []byte) map[string]string {
	var head struct {
		Snapshot struct {
			Unchecked []struct {
				File string   `json:"filePath"`
				Keys []string `json:"keys"`
			} `json:"uncheckedKeysByFile"`
		} `json:"snapshot"`
	}
	if len(report) == 0 || json.Unmarshal(report, &head) != nil {
		return nil
	}
	clean := maps.Clone(keys)
	for _, f := range head.Snapshot.Unchecked {
		rel, err := jest.RelPath(root, f.File)
		if err != nil {
			return nil
		}
		if len(f.Keys) > 0 {
			delete(clean, rel)
		}
	}
	return clean
}
