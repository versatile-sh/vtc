package playwright

import (
	_ "embed"
	"encoding/json"
	"fmt"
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

func factsDir() (string, func(), error) {
	dir, err := os.MkdirTemp("", "vtc-list-")
	if err != nil {
		return "", nil, err
	}
	drop := func() { _ = os.RemoveAll(dir) }
	if strings.Contains(dir, ",") {
		err = fmt.Errorf("%w: the temp folder %s holds a comma, where --reporter cuts its value (fix: set TMPDIR to another folder)", ErrInvalidInput, dir)
	} else {
		err = os.WriteFile(filepath.Join(dir, factsScript), factsReporter, 0o600)
	}
	if err != nil {
		drop()
		return "", nil, err
	}
	return dir, drop, nil
}

type configFacts struct {
	Projects  []ProjectFacts    `json:"projects"`
	Reporters []string          `json:"reporters"`
	Reports   []ReportFile      `json:"reports"`
	Focus     focus             `json:"focus"`
	Apart     map[string]string `json:"apart"`
}

func readFacts(dir string) configFacts {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, factsFile)))
	if err != nil {
		return configFacts{}
	}
	var facts configFacts
	if json.Unmarshal(raw, &facts) != nil {
		return configFacts{}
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
