package cover

import (
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"slices"
)

// Schema is the version of a coverage map file.
const Schema = 1

// Map is the coverage of one full run of a step: the sources each clean spec exercised and the tests it skipped, with the commit it ran on, the files
// that were already changed then (Dirty), Facts, a digest of what else its result depends on, and the served Build when the step names one,
// with the scripts of it each spec's pages loaded (Loads).
type Map struct {
	Schema int                 `json:"schema"`
	Step   string              `json:"step"`
	Commit string              `json:"commit"`
	Dirty  []string            `json:"dirty,omitempty"`
	Facts  string              `json:"facts"`
	Specs  map[string][]string `json:"specs"`
	Skips  map[string][]string `json:"skips,omitempty"`
	Build  *Build              `json:"build,omitempty"`
	Loads  map[string][]string `json:"loads,omitempty"`
}

// Path is where the map of step lives under the state directory.
func Path(state, step string) string {
	return filepath.Join(state, "playwright-coverage", step+".json")
}

// Write stores m atomically, replacing the earlier map whole: coverage of two trees is never merged.
func Write(path string, m Map) error {
	m.Schema = Schema
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".map-*.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Read loads the map at path; ok is false when there is none or it is not a map of this version.
func Read(path string) (Map, bool, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, iofs.ErrNotExist) {
		return Map{}, false, nil
	}
	if err != nil {
		return Map{}, false, err
	}
	var m Map
	if err := json.Unmarshal(data, &m); err != nil {
		return Map{}, false, fmt.Errorf("parse coverage map: %w", err)
	}
	if m.Schema != Schema || m.Commit == "" {
		return Map{}, false, nil
	}
	return m, true, nil
}

// Reach is what changed files reach in a map: the specs that exercised one of them, plus every spec the map has no clean record of.
type Reach struct {
	All    bool
	Reason string
	Specs  map[string]bool
}

// Reached answers for the changed files, relative to the project root, against the specs of the suite, relative to it too.
// It answers All for a changed file that does not exist any more or that no recorded spec exercised.
func (m Map) Reached(root string, changed, specs []string) Reach {
	r := Reach{Specs: map[string]bool{}}
	for _, s := range specs {
		if _, ok := m.Specs[s]; !ok {
			r.Specs[s] = true
		}
	}
	for _, c := range changed {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(c))); err != nil {
			return Reach{All: true, Reason: fmt.Sprintf("changed file %s is gone (deleted or renamed)", c)}
		}
		hit := false
		for _, s := range specs {
			if slices.ContainsFunc(m.Specs[s], func(id string) bool { return Matches(id, c) }) {
				r.Specs[s], hit = true, true
			}
		}
		if !hit {
			return Reach{All: true, Reason: fmt.Sprintf("no recorded spec exercised %s", c)}
		}
	}
	return r
}

// Exercised returns the specs whose record names any of the changed files; a file no spec loaded adds none.
func (m Map) Exercised(changed, specs []string) map[string]bool {
	out := map[string]bool{}
	for _, c := range changed {
		for _, s := range specs {
			if slices.ContainsFunc(m.Specs[s], func(id string) bool { return Matches(id, c) }) {
				out[s] = true
			}
		}
	}
	return out
}

// Merge returns the map of the tree a run left: the fresh records, plus the records of m for the specs that did not run in full,
// unless a file they exercised is among changed and the build differs; a spec that ran in full without a fresh record loses its old one.
func (m Map) Merge(changed []string, ranFull map[string]bool, fresh Map) Map {
	sameBuild := m.Build != nil && fresh.Build != nil && m.Build.Same(*fresh.Build)
	if fresh.Specs == nil {
		fresh.Specs = map[string][]string{}
	}
	if fresh.Skips == nil {
		fresh.Skips = map[string][]string{}
	}
	for spec, ids := range m.Specs {
		if _, ok := fresh.Specs[spec]; ok || ranFull[spec] || slices.Contains(changed, spec) {
			continue
		}
		if !sameBuild && slices.ContainsFunc(ids, func(id string) bool {
			return slices.ContainsFunc(changed, func(c string) bool { return Matches(id, c) })
		}) {
			continue
		}
		fresh.Specs[spec] = ids
		if names := m.Skips[spec]; len(names) > 0 {
			fresh.Skips[spec] = names
		}
		if loads := m.Loads[spec]; len(loads) > 0 {
			if fresh.Loads == nil {
				fresh.Loads = map[string][]string{}
			}
			fresh.Loads[spec] = loads
		}
	}
	return fresh
}
