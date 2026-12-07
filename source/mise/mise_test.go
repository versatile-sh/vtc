package mise_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/gate-engine/core/plan"
	"github.com/versatile-sh/gate-engine/port"
	"github.com/versatile-sh/gate-engine/source/mise"
)

func fixture(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile("testdata/tasks.json")
	if err != nil {
		t.Fatal(err)
	}
	var tasks map[string]json.RawMessage
	if err := json.Unmarshal(data, &tasks); err != nil {
		t.Fatal(err)
	}
	return tasks
}

func source(tasks map[string]json.RawMessage) mise.Source {
	return mise.Source{Info: func(_ context.Context, root, task string) ([]byte, error) {
		if root != "/project" {
			return nil, fmt.Errorf("root %q", root)
		}
		raw, ok := tasks[task]
		if !ok {
			return nil, fmt.Errorf("mise task %q: %w", task, port.ErrNotFound)
		}
		return raw, nil
	}}
}

func TestGateExpandsTheRecordedCheckTask(t *testing.T) {
	g, err := source(fixture(t)).Gate(t.Context(), "/project", "check")
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(g); err != nil {
		t.Fatal(err)
	}
	want := []port.Step{
		{ID: "scripts-no-binaries-sh", Run: []string{"scripts/no-binaries.sh"}},
		{ID: "build", Run: []string{"go build -o .bin/ ./cmd/..."}},
		{ID: "lint", Run: []string{".bin/fmt -check .", "go vet ./...", "golangci-lint run ./...", "cd docs && (npm run check)"}, Needs: []string{"build"}},
		{ID: "test", Run: []string{"go test -race ./...", "cd sub && go test ./..."}, Needs: []string{"build"}},
		{ID: "tool", Run: []string{"go vet ./...", "go test ./..."}, Dir: "tools/gen", Env: map[string]string{"GOWORK": "off"}},
		{ID: "cd-web-npm-ci-npm-test", Run: []string{"cd web && npm ci && npm test"}},
	}
	if len(g.Steps) != len(want) {
		t.Fatalf("steps %+v", g.Steps)
	}
	for i, w := range want {
		s := g.Steps[i]
		if s.ID != w.ID || !slices.Equal(s.Run, w.Run) || !slices.Equal(s.Needs, w.Needs) || s.Dir != w.Dir || fmt.Sprint(s.Env) != fmt.Sprint(w.Env) {
			t.Errorf("step %d:\n got %+v\nwant %+v", i, s, w)
		}
	}
}

func TestGateRejectsParallelGroupEntries(t *testing.T) {
	_, err := source(fixture(t)).Gate(t.Context(), "/project", "group")
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "fix:") {
		t.Fatalf("err %v", err)
	}
}

func TestGateReportsAMissingTask(t *testing.T) {
	_, err := source(fixture(t)).Gate(t.Context(), "/project", "nosuch")
	if !errors.Is(err, port.ErrNotFound) {
		t.Fatalf("err %v", err)
	}
}

func task(name, dir string, run any, depends []string, env []string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"name": name, "dir": dir, "run": run, "depends": depends, "depends_post": []string{}, "wait_for": []string{}, "env": env, "file": nil, "shell": nil})
	return raw
}

func TestNestedTaskWithOwnDirAndEnvGetsAPrefix(t *testing.T) {
	tasks := map[string]json.RawMessage{
		"check": task("check", "/project", []any{map[string]string{"task": "outer"}}, nil, nil),
		"outer": task("outer", "/project/a", []any{"one", map[string]string{"task": "inner"}}, nil, []string{"X=1"}),
		"inner": task("inner", "/project/b", []any{"two || exit 1"}, []string{"prep"}, []string{"Y=it's"}),
		"prep":  task("prep", "/project", "make prep", nil, nil),
	}
	g, err := source(tasks).Gate(t.Context(), "/project", "check")
	if err != nil {
		t.Fatal(err)
	}
	if ids := []string{g.Steps[0].ID, g.Steps[1].ID}; !slices.Equal(ids, []string{"prep", "outer"}) {
		t.Fatalf("ids %v", ids)
	}
	outer := g.Steps[1]
	want := []string{"one", `cd ../b && export Y='it'"'"'s' && unset X && (two || exit 1)`}
	if !slices.Equal(outer.Run, want) || outer.Dir != "a" || !slices.Equal(outer.Needs, []string{"prep"}) {
		t.Fatalf("outer %+v", outer)
	}
}

func TestDependsCycleIsRejected(t *testing.T) {
	tasks := map[string]json.RawMessage{
		"check": task("check", "/project", []any{map[string]string{"task": "a"}}, nil, nil),
		"a":     task("a", "/project", "x", []string{"b"}, nil),
		"b":     task("b", "/project", "y", []string{"a"}, nil),
	}
	_, err := source(tasks).Gate(t.Context(), "/project", "check")
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("err %v", err)
	}
}
