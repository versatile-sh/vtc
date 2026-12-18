// Package sim builds a project folder from a scenario: a copy of an example, a git history and the run records the
// real vtc binary writes while the scenario's steps run.
package sim

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Scenario is one file of testdata/scenarios: the example it starts from and the steps that build its history.
type Scenario struct {
	Name        string            `yaml:"-"`
	Description string            `yaml:"description"`
	Example     string            `yaml:"example"`
	Origin      string            `yaml:"origin"`
	Slow        string            `yaml:"slow"`
	Vars        map[string]string `yaml:"vars"`
	Steps       []Step            `yaml:"steps"`
}

// Step is one action; exactly one of its fields is set.
type Step struct {
	Commit  string            `yaml:"commit"`
	Write   *Write            `yaml:"write"`
	Replace *Replace          `yaml:"replace"`
	Remove  []string          `yaml:"remove"`
	Branch  string            `yaml:"branch"`
	Switch  string            `yaml:"switch"`
	Merge   *Merge            `yaml:"merge"`
	Env     map[string]string `yaml:"env"`
	Run     *Run              `yaml:"run"`
}

// Write replaces a file of the project with the given content.
type Write struct {
	Path    string `yaml:"path"`
	Content string `yaml:"content"`
}

// Replace changes the one occurrence of Old in a file to New.
type Replace struct {
	Path string `yaml:"path"`
	Old  string `yaml:"old"`
	New  string `yaml:"new"`
}

// Merge brings Branch into the current branch: noff (a merge commit), squash (one new commit) or rebase (the
// branch's commits replayed on top, then a fast-forward).
type Merge struct {
	Branch  string `yaml:"branch"`
	Mode    string `yaml:"mode"`
	Message string `yaml:"message"`
}

// Run is vtc run with a gate, Repeat times, with Env on top of the scenario's environment; an empty value unsets a
// variable. Expect, when set, is checked against the record each run writes.
type Run struct {
	Gate   string            `yaml:"gate"`
	Repeat string            `yaml:"repeat"`
	Args   []string          `yaml:"args"`
	Env    map[string]string `yaml:"env"`
	Expect *Expect           `yaml:"expect"`
}

// Expect is what each run of a step must record: its status, and the outcome of named tests or packages.
type Expect struct {
	Status   string            `yaml:"status"`
	Outcomes map[string]string `yaml:"outcomes"`
}

var mergeModes = []string{"noff", "squash", "rebase"}

// Load reads and checks one scenario file; the scenario is named after the file.
func Load(path string) (*Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	s := &Scenario{}
	if err := dec.Decode(s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if err := s.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func (s *Scenario) check() error {
	if s.Example == "" {
		return errors.New("example is required")
	}
	if len(s.Steps) == 0 {
		return errors.New("no steps")
	}
	for i, st := range s.Steps {
		set := 0
		for _, ok := range []bool{st.Commit != "", st.Write != nil, st.Replace != nil, st.Remove != nil, st.Branch != "",
			st.Switch != "", st.Merge != nil, st.Env != nil, st.Run != nil} {
			if ok {
				set++
			}
		}
		if set != 1 {
			return fmt.Errorf("step %d: set exactly one action, found %d", i+1, set)
		}
		if st.Merge != nil && (st.Merge.Branch == "" || !slices.Contains(mergeModes, st.Merge.Mode)) {
			return fmt.Errorf("step %d: merge needs a branch and a mode of %s", i+1, strings.Join(mergeModes, ", "))
		}
		if st.Run != nil && st.Run.Gate == "" {
			return fmt.Errorf("step %d: run needs a gate", i+1)
		}
		if (st.Write != nil && st.Write.Path == "") || (st.Replace != nil && st.Replace.Path == "") {
			return fmt.Errorf("step %d: a path is required", i+1)
		}
	}
	return nil
}

// Names lists the scenarios of a folder, sorted.
func Names(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yml"))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(f), ".yml"))
	}
	slices.Sort(names)
	return names, nil
}
