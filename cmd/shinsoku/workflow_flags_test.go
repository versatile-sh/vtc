package main

import (
	"bytes"
	"context"
	"io/fs"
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

type scriptHolder struct {
	Jobs map[string]struct {
		Steps []struct {
			Run string `yaml:"run"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
	Runs struct {
		Steps []struct {
			Run string `yaml:"run"`
		} `yaml:"steps"`
	} `yaml:"runs"`
}

const (
	variable = `"?\$\{?(?:SHINSOKU|VTC|bin)(?::-[^}]*)?\}?"?`
	command  = `[ \t]+([a-z][a-z-]*\b[^|><;&\n)]*)`
)

var (
	substitution = regexp.MustCompile(`\$\([^()]*\)`)
	pythonCall   = regexp.MustCompile(`\[\s*(?:binary|vtc|shinsoku|bin)\s*,([^\]]*)\]`)
	label        = regexp.MustCompile(`--label "[^"]*"`)
	bareCommand  = regexp.MustCompile(`(?m)(?:^[ \t]*|[;&|(][ \t]*|--[ \t]+|/)shinsoku"?` + command)
	varCommand   = regexp.MustCompile(`(?m)(?:^|[ \t(])` + variable + command)
	quotedBefore = regexp.MustCompile(`"[ \t]*$`)
	scopeArray   = regexp.MustCompile(`scope=\(([^)]*)\)`)
	flagErrors   = []string{"flag provided but not defined", "invalid value", "flag needs an argument", "bad flag syntax", "unknown command"}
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

func invocationsOf(script string) []string {
	var out []string
	for _, m := range bareCommand.FindAllStringSubmatch(script, -1) {
		out = append(out, m[1])
	}
	for _, m := range varCommand.FindAllStringSubmatchIndex(script, -1) {
		if !quotedBefore.MatchString(script[strings.LastIndexByte(script[:m[0]], 10)+1 : m[0]]) {
			out = append(out, script[m[2]:m[3]])
		}
	}
	return out
}

func cleaned(script string) string {
	script = strings.ReplaceAll(script, "\\\n", " ")
	script = substitution.ReplaceAllStringFunc(script, func(s string) string {
		if varCommand.MatchString(s) || bareCommand.MatchString(s) {
			return " " + s[2:len(s)-1] + " \n"
		}
		return "1"
	})
	return label.ReplaceAllString(script, "--label 1")
}

func scriptsOf(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(path, ".py") {
		var calls []string
		for _, m := range pythonCall.FindAllStringSubmatch(string(raw), -1) {
			words := []string{"shinsoku"}
			for _, w := range strings.Split(m[1], ",") {
				w = strings.TrimSpace(w)
				if len(w) > 1 && w[0] == '"' && w[len(w)-1] == '"' {
					words = append(words, w[1:len(w)-1])
				} else if w != "" {
					words = append(words, "1")
				}
			}
			calls = append(calls, strings.Join(words, " "))
		}
		return []string{strings.Join(calls, "\n")}
	}
	if strings.HasSuffix(path, ".sh") {
		var lines []string
		for _, l := range strings.Split(string(raw), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(l), "#") {
				lines = append(lines, l)
			}
		}
		return []string{strings.Join(lines, "\n")}
	}
	var h scriptHolder
	if err := yaml.Unmarshal(raw, &h); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var out []string
	for _, j := range h.Jobs {
		for _, s := range j.Steps {
			out = append(out, s.Run)
		}
	}
	for _, s := range h.Runs.Steps {
		out = append(out, s.Run)
	}
	return out
}

func sources(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, pattern := range []string{"../../.github/workflows/*.yml", "../../action/action.yml", "../../action/*/action.yml", "../../action/*/*/action.yml"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, files...)
	}
	if len(out) == 0 {
		t.Fatal("no workflow or action found")
	}
	err := filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error {
		slash := filepath.ToSlash(p)
		if err == nil && d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git" || strings.Contains(slash, "/testdata")) {
			return filepath.SkipDir
		}
		isScript := strings.Contains(slash, "/tools/") && strings.HasSuffix(p, ".sh")
		isPython := strings.Contains(slash, "/.github/") && strings.HasSuffix(p, ".py")
		if err == nil && !d.IsDir() && (isScript || isPython) {
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEveryShinsokuCommandOfAWorkflowActionOrScriptParsesWithTheRealFlags(t *testing.T) {
	dir := t.TempDir()
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	env := app.Env{Now: time.Now, Dir: dir, Environ: environ, CPUs: 1, Temp: dir, Cache: dir, Registry: app.DefaultRegistry(environ)}
	for _, f := range sources(t) {
		for _, script := range scriptsOf(t, f) {
			script = cleaned(script)
			scopes := scopesOf(script)
			for _, words := range invocationsOf(script) {
				for _, args := range expandWords(words, scopes) {
					var out, errs bytes.Buffer
					app.Run(context.Background(), env, args, &out, &errs)
					for _, bad := range flagErrors {
						if strings.Contains(errs.String(), bad) {
							t.Errorf("%s: shinsoku %s: %s", f, strings.Join(args, " "), strings.TrimSpace(errs.String()))
						}
					}
				}
			}
		}
	}
}

func TestEverySourceKnownToCallShinsokuHoldsScannedInvocations(t *testing.T) {
	want := []string{"workflows/ci.yml", "action/deps-cache/action.yml", "tools/bench/run.sh", "tools/bench/budget.sh", ".github/bench/shard.py"}
	counts := map[string]int{}
	for _, f := range sources(t) {
		for _, script := range scriptsOf(t, f) {
			counts[filepath.ToSlash(f)] += len(invocationsOf(cleaned(script)))
		}
	}
	for _, w := range want {
		n := 0
		for f, c := range counts {
			if strings.HasSuffix(f, w) {
				n += c
			}
		}
		if n == 0 {
			t.Errorf("no invocation scanned in %s", w)
		}
	}
}
