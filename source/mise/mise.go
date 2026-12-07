// Package mise turns a mise task into gate steps: each top-level run entry becomes a step, a task entry is expanded to its leaf commands.
package mise

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/versatile-sh/gate-engine/port"
)

// Info returns the JSON of `mise tasks info <task> --json` run in root.
type Info func(ctx context.Context, root, task string) ([]byte, error)

// Source implements port.StepSource over mise; Info defaults to the mise command line.
type Source struct {
	Info Info
}

// CLI runs the mise command line found on PATH.
func CLI(ctx context.Context, root, task string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "mise", "tasks", "info", task, "--json")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(strings.SplitN(stderr.String(), "\n", 2)[0])
		if strings.Contains(msg, "not found") {
			return nil, fmt.Errorf("mise task %q: %w", task, port.ErrNotFound)
		}
		return nil, fmt.Errorf("mise tasks info %s: %s: %w", task, msg, err)
	}
	return out, nil
}

type task struct {
	Name        string            `json:"name"`
	Depends     []json.RawMessage `json:"depends"`
	DependsPost []json.RawMessage `json:"depends_post"`
	WaitFor     []json.RawMessage `json:"wait_for"`
	Env         json.RawMessage   `json:"env"`
	Dir         string            `json:"dir"`
	Shell       *string           `json:"shell"`
	File        *string           `json:"file"`
	Run         json.RawMessage   `json:"run"`
}

type entry struct {
	command string
	task    string
}

type expander struct {
	root  string
	info  Info
	tasks map[string]*task
	steps []port.Step
	made  map[string]bool
	ids   map[string]bool
}

// Gate expands the mise task named arg into a gate of the same name.
func (s Source) Gate(ctx context.Context, root, arg string) (port.Gate, error) {
	info := s.Info
	if info == nil {
		info = CLI
	}
	e := &expander{root: root, info: info, tasks: map[string]*task{}, made: map[string]bool{}, ids: map[string]bool{}}
	top, err := e.load(ctx, arg)
	if err != nil {
		return port.Gate{}, err
	}
	entries, err := runEntries(top)
	if err != nil {
		return port.Gate{}, err
	}
	topNeeds, err := e.dependsOf(top)
	if err != nil {
		return port.Gate{}, err
	}
	topEnv, err := envOf(top)
	if err != nil {
		return port.Gate{}, err
	}
	for _, ent := range entries {
		if ent.task != "" {
			e.ids[ent.task] = true
		}
	}
	for _, ent := range entries {
		if ent.task != "" {
			if err := e.taskStep(ctx, ent.task, topNeeds, nil); err != nil {
				return port.Gate{}, err
			}
			continue
		}
		e.steps = append(e.steps, port.Step{ID: e.uniqueID(slug(ent.command)), Run: []string{ent.command}, Dir: e.rel(top.Dir), Env: topEnv, Needs: topNeeds})
	}
	return port.Gate{Name: arg, Steps: e.steps}, nil
}

func (e *expander) taskStep(ctx context.Context, name string, extraNeeds, stack []string) error {
	if e.made[name] {
		return nil
	}
	if slices.Contains(stack, name) {
		return fmt.Errorf("mise task %q: depends cycle %s: %w", name, strings.Join(append(stack, name), " -> "), port.ErrInvalid)
	}
	t, err := e.load(ctx, name)
	if err != nil {
		return err
	}
	env, err := envOf(t)
	if err != nil {
		return err
	}
	l := leaves{dir: t.Dir, env: env}
	if err := e.expand(ctx, t, &l, nil); err != nil {
		return err
	}
	for _, dep := range l.depends {
		if err := e.taskStep(ctx, dep, nil, append(stack, name)); err != nil {
			return err
		}
	}
	e.made[name] = true
	needs := slices.Clone(extraNeeds)
	for _, dep := range l.depends {
		if !slices.Contains(needs, dep) {
			needs = append(needs, dep)
		}
	}
	e.ids[name] = true
	e.steps = append(e.steps, port.Step{ID: name, Run: l.commands, Dir: e.rel(t.Dir), Env: env, Needs: needs})
	return nil
}

type leaves struct {
	dir      string
	env      map[string]string
	commands []string
	depends  []string
}

func (e *expander) expand(ctx context.Context, t *task, l *leaves, stack []string) error {
	if slices.Contains(stack, t.Name) {
		return fmt.Errorf("mise task %q: run cycle %s: %w", t.Name, strings.Join(append(stack, t.Name), " -> "), port.ErrInvalid)
	}
	stack = append(stack, t.Name)
	deps, err := e.dependsOf(t)
	if err != nil {
		return err
	}
	for _, d := range deps {
		if !slices.Contains(l.depends, d) {
			l.depends = append(l.depends, d)
		}
	}
	env, err := envOf(t)
	if err != nil {
		return err
	}
	entries, err := runEntries(t)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if ent.task == "" {
			l.commands = append(l.commands, prefix(l, t.Dir, env, ent.command))
			continue
		}
		sub, err := e.load(ctx, ent.task)
		if err != nil {
			return err
		}
		if err := e.expand(ctx, sub, l, stack); err != nil {
			return err
		}
	}
	return nil
}

func prefix(l *leaves, dir string, env map[string]string, command string) string {
	var parts []string
	if dir != l.dir {
		rel, err := filepath.Rel(l.dir, dir)
		if err != nil {
			rel = dir
		}
		parts = append(parts, "cd "+quote(rel))
	}
	for _, k := range sortedKeys(env) {
		if v, ok := l.env[k]; !ok || v != env[k] {
			parts = append(parts, "export "+k+"="+quote(env[k]))
		}
	}
	for _, k := range sortedKeys(l.env) {
		if _, ok := env[k]; !ok {
			parts = append(parts, "unset "+k)
		}
	}
	if len(parts) == 0 {
		return command
	}
	if strings.ContainsAny(command, "#\n") {
		return strings.Join(parts, " && ") + " && {\n" + command + "\n}"
	}
	return strings.Join(parts, " && ") + " && (" + command + ")"
}

func (e *expander) load(ctx context.Context, name string) (*task, error) {
	if t, ok := e.tasks[name]; ok {
		return t, nil
	}
	raw, err := e.info(ctx, e.root, name)
	if err != nil {
		return nil, err
	}
	var t task
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, fmt.Errorf("mise task %q: unexpected JSON from mise tasks info: %w", name, err)
	}
	if t.Name == "" {
		t.Name = name
	}
	if err := supported(&t); err != nil {
		return nil, err
	}
	e.tasks[name] = &t
	return &t, nil
}

func supported(t *task) error {
	switch {
	case len(t.DependsPost) > 0:
		return unsupported(t.Name, "depends_post", "move those tasks into the gate as steps")
	case len(t.WaitFor) > 0:
		return unsupported(t.Name, "wait_for", "express the order with depends")
	case t.Shell != nil && *t.Shell != "":
		return unsupported(t.Name, "shell", "gate runs every command with sh -c; drop shell or edit gate.yml by hand")
	}
	return nil
}

func unsupported(name, field, fix string) error {
	return fmt.Errorf("mise task %q uses %s, which gate does not translate (fix: %s): %w", name, field, fix, port.ErrInvalid)
}

func runEntries(t *task) ([]entry, error) {
	if t.File != nil && *t.File != "" {
		return []entry{{command: quote(*t.File)}}, nil
	}
	if len(t.Run) == 0 || string(t.Run) == "null" {
		return nil, nil
	}
	var single string
	if json.Unmarshal(t.Run, &single) == nil {
		return []entry{{command: single}}, nil
	}
	var list []json.RawMessage
	if err := json.Unmarshal(t.Run, &list); err != nil {
		return nil, fmt.Errorf("mise task %q: run is neither a command nor a list: %w", t.Name, port.ErrInvalid)
	}
	out := make([]entry, 0, len(list))
	for _, raw := range list {
		var cmd string
		if json.Unmarshal(raw, &cmd) == nil {
			out = append(out, entry{command: cmd})
			continue
		}
		var ref struct {
			Task  string   `json:"task"`
			Tasks []string `json:"tasks"`
		}
		if err := json.Unmarshal(raw, &ref); err != nil || ref.Task == "" {
			if len(ref.Tasks) > 0 {
				return nil, unsupported(t.Name, "a parallel {tasks = [...]} entry", "list the tasks as separate {task = ...} entries; gate runs them in parallel by itself")
			}
			return nil, fmt.Errorf("mise task %q: run entry %s is not understood: %w", t.Name, raw, port.ErrInvalid)
		}
		out = append(out, entry{task: ref.Task})
	}
	return out, nil
}

func (e *expander) dependsOf(t *task) ([]string, error) {
	out := make([]string, 0, len(t.Depends))
	for _, raw := range t.Depends {
		var name string
		if err := json.Unmarshal(raw, &name); err != nil {
			var ref struct {
				Task string `json:"task"`
			}
			if err := json.Unmarshal(raw, &ref); err != nil || ref.Task == "" {
				return nil, fmt.Errorf("mise task %q: depends entry %s is not understood: %w", t.Name, raw, port.ErrInvalid)
			}
			name = ref.Task
		}
		if strings.ContainsAny(name, " \t") {
			return nil, unsupported(t.Name, "a depends entry with arguments", "write that dependency as its own step in gate.yml")
		}
		out = append(out, name)
	}
	return out, nil
}

func envOf(t *task) (map[string]string, error) {
	if len(t.Env) == 0 || string(t.Env) == "null" {
		return nil, nil
	}
	var list []string
	if err := json.Unmarshal(t.Env, &list); err == nil {
		env := map[string]string{}
		for _, kv := range list {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return nil, fmt.Errorf("mise task %q: env entry %q has no '=': %w", t.Name, kv, port.ErrInvalid)
			}
			env[k] = v
		}
		if len(env) == 0 {
			return nil, nil
		}
		return env, nil
	}
	var m map[string]string
	if err := json.Unmarshal(t.Env, &m); err != nil {
		return nil, fmt.Errorf("mise task %q: env is not understood: %w", t.Name, port.ErrInvalid)
	}
	if len(m) == 0 {
		return nil, nil
	}
	return m, nil
}

func (e *expander) rel(dir string) string {
	if dir == "" || dir == e.root {
		return ""
	}
	rel, err := filepath.Rel(e.root, dir)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func (e *expander) uniqueID(base string) string {
	id := base
	for n := 2; e.ids[id]; n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	e.ids[id] = true
	return id
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(command string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(command), "-"), "-")
	if len(s) > 32 {
		s = strings.TrimRight(s[:32], "-")
	}
	if s == "" {
		return "step"
	}
	return s
}

func quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-:") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
