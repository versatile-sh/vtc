package tools_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type workflowJob struct {
	Needs yaml.Node `yaml:"needs"`
	If    string    `yaml:"if"`
	Steps []struct {
		Env map[string]string `yaml:"env"`
		Run string            `yaml:"run"`
	} `yaml:"steps"`
}

type workflowFile struct {
	Jobs map[string]workflowJob `yaml:"jobs"`
}

func needsOf(n yaml.Node) []string {
	switch n.Kind {
	case yaml.ScalarNode:
		return []string{n.Value}
	case yaml.SequenceNode:
		var out []string
		for _, c := range n.Content {
			out = append(out, c.Value)
		}
		return out
	}
	return nil
}

func TestEveryAggregateJobFailsWhenAnUpstreamJobDidNotSucceed(t *testing.T) {
	files, err := filepath.Glob("../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("workflows: %v %v", files, err)
	}
	checked := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf workflowFile
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for name, job := range wf.Jobs {
			if name != "test" && !strings.HasSuffix(name, "-check") {
				continue
			}
			checked++
			needs := needsOf(job.Needs)
			if len(needs) == 0 {
				t.Errorf("%s job %s: an aggregate with no needs checks nothing", f, name)
				continue
			}
			if !strings.Contains(job.If, "!cancelled()") && !strings.Contains(job.If, "always()") {
				t.Errorf("%s job %s: its if %q lets an upstream failure skip it, and a skipped job counts as passing", f, name, job.If)
			}
			if strings.Contains(job.If, "result == 'success'") || strings.Contains(job.If, "result==\"success\"") {
				t.Errorf("%s job %s: its if %q skips the job when an upstream job did not succeed", f, name, job.If)
			}
			if len(job.Steps) == 0 {
				t.Errorf("%s job %s: no steps", f, name)
				continue
			}
			first := job.Steps[0]
			body := first.Run
			for _, v := range first.Env {
				body += "\n" + v
			}
			for _, n := range needs {
				if !strings.Contains(body, "needs."+n+".result") {
					t.Errorf("%s job %s: its first step does not read needs.%s.result, so a failed %s can merge green", f, name, n, n)
				}
			}
			if !strings.Contains(first.Run, "exit 1") {
				t.Errorf("%s job %s: its first step never fails on a bad upstream result", f, name)
			}
		}
	}
	if checked == 0 || !slices.ContainsFunc(files, func(f string) bool { return filepath.Base(f) == "ci.yml" }) {
		t.Fatalf("no aggregate job found in %v", files)
	}
}

func TestNoWorkflowPassesAllToAPlanOfATask(t *testing.T) {
	files, err := filepath.Glob("../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("workflows: %v %v", files, err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf workflowFile
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for name, job := range wf.Jobs {
			for _, s := range job.Steps {
				if strings.Contains(s.Run, "scope=(--all)") {
					t.Errorf("%s job %s: plan <task> has no --all flag, an empty scope plans every test", filepath.Base(f), name)
				}
			}
		}
	}
}
