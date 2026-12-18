package sim

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := Root(".")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestEveryScenarioLoads(t *testing.T) {
	root := repoRoot(t)
	names, err := Names(Scenarios(root))
	if err != nil || len(names) == 0 {
		t.Fatalf("names %v: %v", names, err)
	}
	for _, n := range names {
		if _, err := Load(filepath.Join(Scenarios(root), n+".yml")); err != nil {
			t.Error(err)
		}
	}
}

func TestLoadRefuses(t *testing.T) {
	cases := map[string]string{
		"two actions":   "example: go\nsteps:\n  - {commit: a, branch: b}\n",
		"no example":    "steps:\n  - commit: a\n",
		"unknown key":   "example: go\nsteps:\n  - comit: a\n",
		"merge mode":    "example: go\nsteps:\n  - merge: {branch: b, mode: ff}\n",
		"run with gate": "example: go\nsteps:\n  - run: {repeat: \"2\"}\n",
	}
	for name, body := range cases {
		path := filepath.Join(t.TempDir(), "bad.yml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
}

func runs(t *testing.T, s *Scenario) int {
	t.Helper()
	n := 0
	for _, st := range s.Steps {
		if st.Run == nil {
			continue
		}
		if st.Run.Repeat == "" {
			n++
			continue
		}
		k, err := strconv.Atoi(os.Expand(st.Run.Repeat, func(k string) string { return s.Vars[k] }))
		if err != nil {
			t.Fatal(err)
		}
		n += k
	}
	return n
}

func commitOf(t *testing.T, record string) string {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Git struct {
			Commit string `json:"commit"`
		} `json:"git"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Git.Commit
}

func branchMerged(t *testing.T, dir string, res *Result, branch string) bool {
	t.Helper()
	for _, r := range res.Runs {
		if r.Branch != branch {
			continue
		}
		cmd := exec.CommandContext(t.Context(), "git", "merge-base", "--is-ancestor", commitOf(t, r.Record), "main")
		cmd.Dir = dir
		return cmd.Run() == nil
	}
	t.Fatalf("no run on %s", branch)
	return false
}

var merged = map[string]bool{"merge-noff": true, "agent-handoff": true, "merge-squash": false, "merge-rebase": false}

func TestScenariosEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil || os.Getenv("VTC_SKIP_SIM_E2E") != "" {
		t.Skip("go is not on PATH or VTC_SKIP_SIM_E2E is set")
	}
	root := repoRoot(t)
	names, err := Names(Scenarios(root))
	if err != nil {
		t.Fatal(err)
	}
	bin, err := BuildVTC(t.Context(), root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	slots := make(chan struct{}, 3)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			s, err := Load(filepath.Join(Scenarios(root), name+".yml"))
			if err != nil {
				t.Fatal(err)
			}
			if s.Slow != "" && testing.Short() {
				t.Skip("short mode: slow scenario: " + s.Slow)
			}
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()
			out := t.TempDir()
			res, err := Build(t.Context(), s, Options{Root: root, Out: out, VTC: bin, Env: os.Environ()})
			if err != nil {
				t.Fatal(err)
			}
			if got, want := len(res.Runs), runs(t, s); got != want {
				t.Fatalf("%d runs, want %d", got, want)
			}
			for _, r := range res.Runs {
				if !strings.HasPrefix(r.Record, out) || (r.Status != "passed" && r.Status != "failed") {
					t.Errorf("run %+v", r)
				}
			}
			if want, ok := merged[name]; ok && branchMerged(t, out, res, "fix/tea-price") != want {
				t.Errorf("runs of fix/tea-price merged into main: %v, want %v", !want, want)
			}
		})
	}
}
