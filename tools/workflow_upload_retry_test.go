package tools_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type uploadStep struct {
	ID              string            `yaml:"id"`
	If              string            `yaml:"if"`
	Uses            string            `yaml:"uses"`
	ContinueOnError bool              `yaml:"continue-on-error"`
	With            map[string]string `yaml:"with"`
}

type uploadJob struct {
	Steps []uploadStep `yaml:"steps"`
}

func TestEveryArtifactUploadIsRetriedOnceBeforeItFailsTheJob(t *testing.T) {
	files, err := filepath.Glob("../.github/workflows/ci.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("workflows: %v %v", files, err)
	}
	checked := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			Jobs map[string]uploadJob `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for name, job := range wf.Jobs {
			for i, s := range job.Steps {
				if !strings.HasPrefix(s.Uses, "actions/upload-artifact@") || strings.TrimSpace(s.If) == "failure()" || strings.Contains(s.If, ".outcome == 'failure'") {
					continue
				}
				checked++
				where := f + " job " + name + " upload of " + s.With["name"]
				if s.ID == "" || !s.ContinueOnError {
					t.Errorf("%s: the first upload needs an id and continue-on-error: true so a transient failure can be retried", where)
					continue
				}
				if i+1 >= len(job.Steps) {
					t.Errorf("%s: no retry step follows it", where)
					continue
				}
				retry := job.Steps[i+1]
				switch {
				case !strings.HasPrefix(retry.Uses, "actions/upload-artifact@") || retry.With["name"] != s.With["name"]:
					t.Errorf("%s: the next step must upload the same artifact name again", where)
				case retry.ContinueOnError:
					t.Errorf("%s: the retry must not continue on error, or a lost record would pass", where)
				case !strings.Contains(retry.If, "steps."+s.ID+".outcome == 'failure'") || !strings.Contains(retry.If, "!cancelled()"):
					t.Errorf("%s: the retry must run when !cancelled() and the first upload failed (got %q)", where, retry.If)
				case retry.With["overwrite"] != "true":
					t.Errorf("%s: the retry must overwrite the artifact", where)
				}
			}
		}
	}
	if checked < 5 {
		t.Fatalf("checked %d uploads: the scan did not reach the workflows", checked)
	}
}
