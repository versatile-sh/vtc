package app

import (
	"slices"
	"testing"
)

func TestFullRunEventNamesTheEventsThatRunEverything(t *testing.T) {
	cases := []struct {
		name    string
		environ []string
		want    string
	}{
		{"a pull request narrows", []string{"GITHUB_EVENT_NAME=pull_request", "GITHUB_REF=refs/pull/7/merge"}, ""},
		{"a push to another branch narrows", []string{"GITHUB_EVENT_NAME=push", "GITHUB_REF=refs/heads/feature"}, ""},
		{"a push to the default branch runs all", []string{"GITHUB_EVENT_NAME=push", "GITHUB_REF=refs/heads/main"}, "a push to the default branch"},
		{"a schedule runs all", []string{"GITHUB_EVENT_NAME=schedule", "GITHUB_REF=refs/heads/feature"}, "a scheduled run"},
		{"a gitlab schedule runs all", []string{"CI_PIPELINE_SOURCE=schedule"}, "a scheduled run"},
		{"a gitlab push to the default branch runs all", []string{"CI_DEFAULT_BRANCH=main", "CI_COMMIT_BRANCH=main"}, "a push to the default branch"},
		{"a gitlab push to another branch narrows", []string{"CI_DEFAULT_BRANCH=main", "CI_COMMIT_BRANCH=topic"}, ""},
		{"no CI narrows", nil, ""},
		{"a push with no known default branch runs all", []string{"GITHUB_EVENT_NAME=push", "GITHUB_REF=refs/heads/main"}, "a push, and the default branch is unknown"},
	}
	for _, c := range cases {
		name := "origin/main"
		if c.want == "a push, and the default branch is unknown" {
			name = ""
		}
		asked := false
		got := fullRunEvent(Env{Environ: c.environ}, func() string { asked = true; return name })
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if asked != slices.Contains(c.environ, "GITHUB_EVENT_NAME=push") {
			t.Errorf("%s: the default branch was asked for: %v; git names it only for a push", c.name, asked)
		}
	}
}
