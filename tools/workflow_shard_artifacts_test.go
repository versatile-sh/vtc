package tools_test

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

var (
	yamlBlock  = regexp.MustCompile("(?ms)^```yaml\n(.*?)^```$")
	expression = regexp.MustCompile(`\$\{\{.*?\}\}`)
)

type artifactStep struct {
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

func (s artifactStep) uploads() string {
	if !strings.HasPrefix(s.Uses, "actions/upload-artifact@") {
		return ""
	}
	return expression.ReplaceAllString(s.With["name"], "0")
}

func (s artifactStep) downloads(name string) bool {
	if !strings.HasPrefix(s.Uses, "actions/download-artifact@") {
		return false
	}
	matched, err := path.Match(s.With["pattern"], name)
	return s.With["name"] == name || err == nil && matched
}

type artifactJob struct {
	Needs yaml.Node      `yaml:"needs"`
	Steps []artifactStep `yaml:"steps"`
}

type artifactWorkflow struct {
	Jobs map[string]artifactJob `yaml:"jobs"`
}

func (w artifactWorkflow) isNeeded(id string) bool {
	for _, job := range w.Jobs {
		if slices.Contains(needsOf(job.Needs), id) {
			return true
		}
	}
	return false
}

func (w artifactWorkflow) isDownloaded(name string) bool {
	for _, job := range w.Jobs {
		if slices.ContainsFunc(job.Steps, func(s artifactStep) bool { return s.downloads(name) }) {
			return true
		}
	}
	return false
}

func documentedWorkflows(t *testing.T) map[string]artifactWorkflow {
	t.Helper()
	texts := map[string]string{}
	examples, err := filepath.Glob("../examples/workflows/*.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range examples {
		texts[filepath.Base(f)] = read(t, f)
	}
	docs, err := filepath.Glob("../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(docs, "../README.md") {
		for i, m := range yamlBlock.FindAllStringSubmatch(read(t, f), -1) {
			if strings.HasPrefix(m[1], "jobs:\n") || strings.Contains(m[1], "\njobs:\n") {
				texts[fmt.Sprintf("%s, yaml block %d", filepath.Base(f), i+1)] = m[1]
			}
		}
	}
	out := map[string]artifactWorkflow{}
	for name, text := range texts {
		var w artifactWorkflow
		if err := yaml.Unmarshal([]byte(text), &w); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out[name] = w
	}
	if len(out) < 7 {
		t.Fatalf("found %d documented workflows: the scan did not reach the examples and the README", len(out))
	}
	return out
}

func TestADocumentedWorkflowDownloadsWhatItsJobsUpload(t *testing.T) {
	for file, w := range documentedWorkflows(t) {
		checked := 0
		for id, job := range w.Jobs {
			if !w.isNeeded(id) {
				continue
			}
			for _, step := range job.Steps {
				name := step.uploads()
				if name == "" {
					continue
				}
				checked++
				if !w.isDownloaded(name) {
					t.Errorf("%s: job %s uploads %s, which no job downloads", file, id, name)
				}
			}
		}
		if checked == 0 {
			t.Errorf("%s: no job uploads what another one needs", file)
		}
	}
}

func TestADocumentedCheckReadsTheFoldersItDownloaded(t *testing.T) {
	for file, w := range documentedWorkflows(t) {
		downloads := 0
		for id, job := range w.Jobs {
			for i, step := range job.Steps {
				if step.With["pattern"] == "" {
					continue
				}
				downloads++
				want := step.With["path"] + "/" + step.With["pattern"]
				folders := regexp.MustCompile(regexp.QuoteMeta(step.With["path"]) + `/[^\s"')]+`)
				var got []string
				for _, later := range job.Steps[i+1:] {
					got = append(got, folders.FindAllString(later.Run, -1)...)
				}
				if len(got) == 0 || slices.ContainsFunc(got, func(g string) bool { return g != want }) {
					t.Errorf("%s: job %s downloads into %s and its commands read %q", file, id, want, got)
				}
			}
		}
		if downloads != 1 {
			t.Errorf("%s: %d downloads of the shard artifacts, want one", file, downloads)
		}
	}
}

func exampleUploads(t *testing.T) map[string][]string {
	t.Helper()
	files := map[string][]string{}
	for file, w := range documentedWorkflows(t) {
		if filepath.Ext(file) != ".yml" {
			continue
		}
		for _, job := range w.Jobs {
			for _, step := range job.Steps {
				if name := step.uploads(); name != "" {
					files[name] = append(files[name], file)
				}
			}
		}
	}
	for _, of := range files {
		slices.Sort(of)
	}
	return files
}

func TestTheShardArtifactsOfAnExampleNameTheirSuite(t *testing.T) {
	files := exampleUploads(t)
	maps.DeleteFunc(files, func(name string, _ []string) bool { return !strings.HasSuffix(name, "shard-0") })
	if len(files) < 4 {
		t.Fatalf("the examples upload the shards %v, want a name per suite", files)
	}
	for name, of := range files {
		if len(of) > 1 && !slices.Equal(of, []string{"go-matrix.yml", "jest-matrix.yml"}) {
			t.Errorf("%v all upload %s, so whoever reads the artifacts cannot tell the suites apart", of, name)
		}
	}
}

func TestTheCypressAndSpecExamplesShareNoArtifactName(t *testing.T) {
	checked := 0
	for name, of := range exampleUploads(t) {
		if !slices.Contains(of, "cypress-matrix.yml") && !slices.Contains(of, "spec-matrix.yml") {
			continue
		}
		if checked++; len(of) > 1 {
			t.Errorf("%v upload %s, so they clash when they are joined in one workflow", of, name)
		}
	}
	if checked < 6 {
		t.Errorf("checked %d artifact names of the two examples, want the binary, the plan and the shards of each", checked)
	}
}
