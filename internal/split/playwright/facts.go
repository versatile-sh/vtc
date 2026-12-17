package playwright

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// ProjectFacts is what a project of the config says about the others and about where its tests go, which the JSON report leaves out.
type ProjectFacts struct {
	Name         string   `json:"name"`
	Dependencies []string `json:"dependencies"`
	Teardown     string   `json:"teardown"`
	BaseURL      string   `json:"baseURL"`
	StorageState string   `json:"storageState"`
}

//go:embed facts.cjs
var factsReporter []byte

const (
	factsScript = "facts.cjs"
	factsFile   = "facts.json"
)

func factsDir() (string, func()) {
	dir, err := os.MkdirTemp("", "vtc-list-")
	if err != nil {
		return "", func() {}
	}
	drop := func() { _ = os.RemoveAll(dir) }
	if strings.Contains(dir, ",") || os.WriteFile(filepath.Join(dir, factsScript), factsReporter, 0o600) != nil {
		drop()
		return "", func() {}
	}
	return dir, drop
}

func readFacts(dir string) []ProjectFacts {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, factsFile)))
	if err != nil {
		return nil
	}
	var facts []ProjectFacts
	if json.Unmarshal(raw, &facts) != nil {
		return nil
	}
	return facts
}

type jsonProject struct {
	Name         string    `json:"name"`
	OutputDir    string    `json:"outputDir"`
	TestDir      string    `json:"testDir"`
	Dependencies *[]string `json:"dependencies"`
	Teardown     string    `json:"teardown"`
	Use          struct {
		BaseURL      string `json:"baseURL"`
		StorageState any    `json:"storageState"`
	} `json:"use"`
}

func (r jsonReport) facts() (out []ProjectFacts, known bool) {
	projects := r.Config.Filtered
	if len(projects) == 0 {
		projects = r.Config.Projects
	}
	known = len(r.Config.Projects) <= 1
	for _, p := range projects {
		f := ProjectFacts{Name: p.Name, Teardown: p.Teardown, BaseURL: p.Use.BaseURL}
		if p.Dependencies != nil {
			f.Dependencies, known = *p.Dependencies, true
		}
		f.StorageState, _ = p.Use.StorageState.(string)
		out = append(out, f)
	}
	return out, known
}
