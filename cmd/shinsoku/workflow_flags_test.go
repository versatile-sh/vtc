package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
	"go.yaml.in/yaml/v3"
)

type workflowFile struct {
	Jobs map[string]struct {
		Steps []struct {
			Run string `yaml:"run"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

var (
	substitution = regexp.MustCompile(`\$\([^()]*\)`)
	label        = regexp.MustCompile(`--label "[^"]*"`)
	invocation   = regexp.MustCompile(`(?:^|[\s"/])shinsoku"?\s+((?:run|plan|test|times|check|deps|ls|verify|inputs|report|compare|history|runs|profile|jest|playwright|init|shadow|version)\b[^|><;&\n]*)`)
	scopeArray   = regexp.MustCompile(`scope=\(([^)]*)\)`)
	flagErrors   = []string{"flag provided but not defined", "invalid value", "flag needs an argument", "bad flag syntax"}
)

func expandWords(words string, scopes [][]string) [][]string {
	out := [][]string{nil}
	for _, w := range strings.Fields(words) {
		w = strings.Trim(w, `"'`)
		var next [][]string
		for _, base := range out {
			switch {
			case strings.Contains(w, "scope[@]"):
				for _, sc := range scopes {
					next = append(next, slices.Concat(base, sc))
				}
			case strings.Contains(w, "$"):
				next = append(next, append(slices.Clone(base), "1"))
			default:
				next = append(next, append(slices.Clone(base), w))
			}
		}
		out = next
	}
	return out
}

func scopesOf(script string) [][]string {
	scopes := [][]string{nil}
	for _, m := range scopeArray.FindAllStringSubmatch(script, -1) {
		var words []string
		for _, w := range strings.Fields(m[1]) {
			if strings.Contains(w, "$") {
				w = "1"
			}
			words = append(words, strings.Trim(w, `"'`))
		}
		scopes = append(scopes, words)
	}
	return scopes
}

func TestEveryShinsokuCommandOfAWorkflowParsesWithTheRealFlags(t *testing.T) {
	files, err := filepath.Glob("../../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("workflows: %v %v", files, err)
	}
	dir := t.TempDir()
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	env := app.Env{Now: time.Now, Dir: dir, Environ: environ, CPUs: 1, Temp: dir, Cache: dir, Registry: app.DefaultRegistry(environ)}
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
			for _, step := range job.Steps {
				script := label.ReplaceAllString(substitution.ReplaceAllString(strings.ReplaceAll(step.Run, "\\\n", " "), "1"), "--label 1")
				scopes := scopesOf(script)
				for _, m := range invocation.FindAllStringSubmatch(script, -1) {
					for _, args := range expandWords(m[1], scopes) {
						checked++
						var out, errs bytes.Buffer
						app.Run(context.Background(), env, args, &out, &errs)
						for _, bad := range flagErrors {
							if strings.Contains(errs.String(), bad) {
								t.Errorf("%s job %s: shinsoku %s: %s", filepath.Base(f), name, strings.Join(args, " "), strings.TrimSpace(errs.String()))
							}
						}
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no shinsoku invocation found in any workflow")
	}
}
