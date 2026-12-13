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

	"github.com/versatile-sh/vtc/core/plan"
	"github.com/versatile-sh/vtc/internal/source/mise"
	"github.com/versatile-sh/vtc/port"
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
	g, err := source(fixture(t)).Gate(t.Context(), "/project", "check", port.SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(g); err != nil {
		t.Fatal(err)
	}
	want := []port.Step{
		{ID: "scripts-no-binaries-sh", Run: []string{"scripts/no-binaries.sh"}},
		{ID: "build", Run: []string{"go build -o .bin/ ./cmd/..."}, Needs: []string{"scripts-no-binaries-sh"}},
		{ID: "lint", Run: []string{".bin/fmt -check .", "go vet ./...", "golangci-lint run ./...", "cd docs && (npm run check)"}, Needs: []string{"build"}},
		{ID: "test", Run: []string{"go test -race ./...", "cd sub && go test ./..."}, Needs: []string{"build", "lint"}},
		{ID: "tool", Run: []string{"go vet ./...", "go test ./..."}, Dir: "tools/gen", Env: map[string]string{"GOWORK": "off"}, Needs: []string{"test"}},
		{ID: "cd-web-npm-ci-npm-test", Run: []string{"cd web && npm ci && npm test"}, Needs: []string{"tool"}},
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
	_, err := source(fixture(t)).Gate(t.Context(), "/project", "group", port.SourceOptions{})
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "fix:") {
		t.Fatalf("err %v", err)
	}
}

func TestGateReportsAMissingTask(t *testing.T) {
	_, err := source(fixture(t)).Gate(t.Context(), "/project", "nosuch", port.SourceOptions{})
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
	g, err := source(tasks).Gate(t.Context(), "/project", "check", port.SourceOptions{})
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

func expandTasks() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"check":    task("check", "/project", []any{map[string]string{"task": "lint"}, map[string]string{"task": "report"}}, nil, nil),
		"lint":     task("lint", "/project", []any{`test -z "$(gofmt -l .)"`, "go vet ./...", map[string]string{"task": "golangci"}, "vlint ./..."}, nil, nil),
		"golangci": task("golangci", "/project", "golangci-lint run ./...", nil, nil),
		"report":   task("report", "/project", "make report", []string{"lint"}, nil),
	}
}

func shape(g port.Gate) []string {
	var out []string
	for _, s := range g.Steps {
		out = append(out, s.ID+" <- "+strings.Join(s.Needs, ",")+" : "+strings.Join(s.Run, " ; "))
	}
	return out
}

func TestExpandTurnsEachCommandIntoAChainedStep(t *testing.T) {
	for _, expand := range []string{"lint", mise.All} {
		t.Run(expand, func(t *testing.T) {
			g, err := source(expandTasks()).Gate(t.Context(), "/project", "check", port.SourceOptions{Expand: []string{expand}})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{
				`lint-01 <-  : test -z "$(gofmt -l .)"`,
				"lint-go-vet <- lint-01 : go vet ./...",
				"lint-golangci <- lint-go-vet : golangci-lint run ./...",
				"lint-vlint <- lint-golangci : vlint ./...",
				"report <- lint-vlint : make report",
			}
			if got := shape(g); !slices.Equal(got, want) {
				t.Fatalf("steps\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if err := plan.Validate(g); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestIndependentDropsTheChainAndFansIn(t *testing.T) {
	g, err := source(expandTasks()).Gate(t.Context(), "/project", "check", port.SourceOptions{Independent: []string{"lint"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`lint-01 <-  : test -z "$(gofmt -l .)"`,
		"lint-go-vet <-  : go vet ./...",
		"lint-golangci <-  : golangci-lint run ./...",
		"lint-vlint <-  : vlint ./...",
		"report <- lint-01,lint-go-vet,lint-golangci,lint-vlint : make report",
	}
	if got := shape(g); !slices.Equal(got, want) {
		t.Fatalf("steps\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestDefaultKeepsOneStepPerTask(t *testing.T) {
	g, err := source(expandTasks()).Gate(t.Context(), "/project", "check", port.SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := shape(g); len(got) != 2 || !strings.HasPrefix(got[0], "lint <-  : ") || got[1] != "report <- lint : make report" {
		t.Fatalf("steps %q", got)
	}
}

func TestExpandRejectsAnUnknownTask(t *testing.T) {
	_, err := source(expandTasks()).Gate(t.Context(), "/project", "check", port.SourceOptions{Expand: []string{"nosuch"}})
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "fix:") {
		t.Fatalf("err %v", err)
	}
}

func TestDependsCycleIsRejected(t *testing.T) {
	tasks := map[string]json.RawMessage{
		"check": task("check", "/project", []any{map[string]string{"task": "a"}}, nil, nil),
		"a":     task("a", "/project", "x", []string{"b"}, nil),
		"b":     task("b", "/project", "y", []string{"a"}, nil),
	}
	_, err := source(tasks).Gate(t.Context(), "/project", "check", port.SourceOptions{})
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("err %v", err)
	}
}

func topLevel(run string) map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"ci":        json.RawMessage(`{"name":"ci","run":` + run + `}`),
		"gen#proto": json.RawMessage(`{"name":"gen#proto","run":"protoc x"}`),
	}
}

func TestTopLevelEntriesAreChainedInFileOrderUnlessIndependent(t *testing.T) {
	tasks := topLevel(`["mkdir -p .bin && build-tool > .bin/tool", ".bin/tool --check", {"task":"gen#proto"}]`)
	g, err := source(tasks).Gate(t.Context(), "/project", "ci", port.SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(g); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range g.Steps {
		got = append(got, s.ID+"<"+strings.Join(s.Needs, ","))
	}
	want := []string{"mkdir-p-bin-build-tool-bin-tool<", "bin-tool-check<mkdir-p-bin-build-tool-bin-tool", "gen-proto<bin-tool-check"}
	if !slices.Equal(got, want) {
		t.Fatalf("steps %v, want %v: mise runs top-level entries in sequence and an id never holds '#'", got, want)
	}
	free, err := source(tasks).Gate(t.Context(), "/project", "ci", port.SourceOptions{Independent: []string{"ci"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range free.Steps {
		if len(s.Needs) > 0 {
			t.Fatalf("--independent ci must release the chain, got %+v", free.Steps)
		}
	}
}

func TestInlineCommandsKeepTheErrexitOfMise(t *testing.T) {
	g, err := source(topLevel(`["false; echo after", "a\nb", "plain && fine"]`)).Gate(t.Context(), "/project", "ci", port.SourceOptions{Independent: []string{"all"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"set -e; false; echo after", "set -e\na\nb", "plain && fine"}
	for i, s := range g.Steps {
		if s.Run[0] != want[i] {
			t.Fatalf("step %d runs %q, want %q", i, s.Run[0], want[i])
		}
	}
}

func TestShebangScriptsAreRefusedNotPrefixed(t *testing.T) {
	for _, run := range []string{`["#!/usr/bin/env bash\nset -u\necho a"]`, `"#!/usr/bin/env python3\nprint(1)"`} {
		_, err := source(topLevel(run)).Gate(t.Context(), "/project", "ci", port.SourceOptions{})
		if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "#!") {
			t.Fatalf("run %s: err %v, want a refusal that names the shebang", run, err)
		}
	}
}
