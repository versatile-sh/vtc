package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/versatile-sh/vtc/internal/trace"
)

// Options say where a scenario is built, with which vtc binary and from which environment (KEY=value entries).
type Options struct {
	Root string
	Out  string
	VTC  string
	Env  []string
	Vars map[string]string
	Log  io.Writer
}

// RunResult is one vtc run of a scenario: the branch it ran on, its exit status and the record it wrote.
type RunResult struct {
	Branch string
	Exit   int
	Record string
	Status string
}

// Result is what a scenario left in its folder.
type Result struct {
	Runs []RunResult
}

type builder struct {
	s     *Scenario
	o     Options
	vars  map[string]string
	env   map[string]string
	state string
	res   Result
}

// Build copies the scenario's example into o.Out, which must be missing or empty, and runs its steps there.
func Build(ctx context.Context, s *Scenario, o Options) (*Result, error) {
	if o.Log == nil {
		o.Log = io.Discard
	}
	out, err := filepath.Abs(o.Out)
	if err != nil {
		return nil, err
	}
	o.Out = out
	if entries, err := os.ReadDir(out); err == nil && len(entries) > 0 {
		return nil, fmt.Errorf("%s is not empty", out)
	}
	src := filepath.Join(o.Root, "examples", s.Example)
	if err := os.CopyFS(out, os.DirFS(src)); err != nil {
		return nil, fmt.Errorf("copy example %s: %w", s.Example, err)
	}
	state, err := os.MkdirTemp("", "vtcsim-state-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(state)
	b := &builder{s: s, o: o, state: state, env: map[string]string{}, vars: map[string]string{"OUT": out}}
	for k, v := range s.Vars {
		b.vars[k] = v
	}
	for k, v := range o.Vars {
		b.vars[k] = v
	}
	if err := b.git(ctx, "init", "-q", "-b", "main"); err != nil {
		return nil, err
	}
	if s.Origin != "" {
		if err := b.git(ctx, "remote", "add", "origin", s.Origin); err != nil {
			return nil, err
		}
	}
	for i, st := range s.Steps {
		if err := b.step(ctx, st); err != nil {
			return &b.res, fmt.Errorf("scenario %s, step %d: %w", s.Name, i+1, err)
		}
	}
	return &b.res, nil
}

func (b *builder) expand(s string) (string, error) {
	var missing []string
	out := os.Expand(s, func(k string) string {
		v, ok := b.vars[k]
		if !ok {
			missing = append(missing, k)
		}
		return v
	})
	if missing != nil {
		return "", fmt.Errorf("unknown variable %s (pass --var %s=<value>)", missing[0], missing[0])
	}
	return out, nil
}

func (b *builder) path(rel string) (string, error) {
	p := filepath.Join(b.o.Out, filepath.FromSlash(rel))
	if !strings.HasPrefix(p, b.o.Out+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q leaves the project", rel)
	}
	return p, nil
}

func (b *builder) step(ctx context.Context, st Step) error {
	switch {
	case st.Commit != "":
		if err := b.git(ctx, "add", "-A"); err != nil {
			return err
		}
		return b.git(ctx, "commit", "-q", "-m", st.Commit)
	case st.Write != nil:
		p, err := b.path(st.Write.Path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(st.Write.Content), 0o600)
	case st.Replace != nil:
		return b.replace(*st.Replace)
	case st.Remove != nil:
		for _, rel := range st.Remove {
			p, err := b.path(rel)
			if err != nil {
				return err
			}
			if err := os.RemoveAll(p); err != nil {
				return err
			}
		}
		return nil
	case st.Branch != "":
		return b.git(ctx, "switch", "-q", "-c", st.Branch)
	case st.Switch != "":
		return b.git(ctx, "switch", "-q", st.Switch)
	case st.Merge != nil:
		return b.merge(ctx, *st.Merge)
	case st.Env != nil:
		for k, v := range st.Env {
			x, err := b.expand(v)
			if err != nil {
				return err
			}
			b.env[k] = x
		}
		return nil
	default:
		return b.run(ctx, *st.Run)
	}
}

func (b *builder) replace(r Replace) error {
	p, err := b.path(r.Path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	if n := strings.Count(string(data), r.Old); n != 1 {
		return fmt.Errorf("replace in %s: %q occurs %d times, want 1", r.Path, r.Old, n)
	}
	return os.WriteFile(p, []byte(strings.Replace(string(data), r.Old, r.New, 1)), 0o600)
}

func (b *builder) merge(ctx context.Context, m Merge) error {
	msg := m.Message
	if msg == "" {
		msg = "Merge " + m.Branch
	}
	switch m.Mode {
	case "noff":
		return b.git(ctx, "merge", "-q", "--no-ff", m.Branch, "-m", msg)
	case "squash":
		if err := b.git(ctx, "merge", "-q", "--squash", m.Branch); err != nil {
			return err
		}
		return b.git(ctx, "commit", "-q", "-m", msg)
	}
	into, err := b.output(ctx, "branch", "--show-current")
	if err != nil {
		return err
	}
	if err := b.git(ctx, "rebase", "-q", into, m.Branch); err != nil {
		return err
	}
	if err := b.git(ctx, "switch", "-q", into); err != nil {
		return err
	}
	return b.git(ctx, "merge", "-q", "--ff-only", m.Branch)
}

func (b *builder) gitCmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = b.o.Out
	cmd.Env = append(slices.Clone(b.o.Env), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=demo", "GIT_AUTHOR_EMAIL=demo@example.invalid",
		"GIT_COMMITTER_NAME=demo", "GIT_COMMITTER_EMAIL=demo@example.invalid")
	return cmd
}

func (b *builder) git(ctx context.Context, args ...string) error {
	_, err := b.output(ctx, args...)
	return err
}

func (b *builder) output(ctx context.Context, args ...string) (string, error) {
	out, err := trace.CombinedOutput(ctx, b.gitCmd(ctx, args...))
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return strings.TrimSpace(string(out)), nil
}

func (b *builder) runEnv(extra map[string]string) ([]string, error) {
	env := map[string]string{}
	for _, kv := range b.o.Env {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(k, "VTC_EXAMPLE_") {
			env[k] = v
		}
	}
	env["VTC_EXAMPLE_STATE"] = b.state
	for _, layer := range []map[string]string{b.env, extra} {
		for k, v := range layer {
			x, err := b.expand(v)
			if err != nil {
				return nil, err
			}
			env[k] = x
		}
	}
	list := make([]string, 0, len(env))
	for k, v := range env {
		if v != "" {
			list = append(list, k+"="+v)
		}
	}
	slices.Sort(list)
	return list, nil
}

func (b *builder) run(ctx context.Context, r Run) error {
	n := 1
	if r.Repeat != "" {
		x, err := b.expand(r.Repeat)
		if err != nil {
			return err
		}
		if n, err = strconv.Atoi(x); err != nil || n < 1 {
			return fmt.Errorf("repeat %q is not a positive count", x)
		}
	}
	env, err := b.runEnv(r.Env)
	if err != nil {
		return err
	}
	branch, err := b.output(ctx, "branch", "--show-current")
	if err != nil {
		return err
	}
	for i := range n {
		before, err := b.records()
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, b.o.VTC, append([]string{"run", "--gate", r.Gate}, r.Args...)...)
		cmd.Dir, cmd.Env = b.o.Out, env
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err = trace.Run(ctx, cmd)
		code := cmd.ProcessState.ExitCode()
		if err != nil && code != 1 {
			return fmt.Errorf("vtc run --gate %s exited %d: %w\n%s", r.Gate, code, err, tail(out.Bytes()))
		}
		rr, err := b.newRecord(before)
		if err != nil {
			return err
		}
		rr.Branch, rr.Exit = branch, code
		fmt.Fprintf(b.o.Log, "run %d on %s (%d/%d): %s, exit %d\n", len(b.res.Runs)+1, branch, i+1, n, rr.Status, code)
		if err := check(r.Expect, rr.Record); err != nil {
			return fmt.Errorf("run %d of %d: %w", i+1, n, err)
		}
		b.res.Runs = append(b.res.Runs, rr)
	}
	return nil
}

func tail(b []byte) []byte {
	const keep = 4096
	if len(b) > keep {
		return b[len(b)-keep:]
	}
	return b
}

func (b *builder) records() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(b.o.Out, ".vtc", "runs"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, err
}

func (b *builder) newRecord(before []string) (RunResult, error) {
	after, err := b.records()
	if err != nil {
		return RunResult{}, err
	}
	var fresh []string
	for _, n := range after {
		if !slices.Contains(before, n) {
			fresh = append(fresh, n)
		}
	}
	if len(fresh) != 1 {
		return RunResult{}, fmt.Errorf("vtc run wrote %d run records, want 1", len(fresh))
	}
	rec := filepath.Join(b.o.Out, ".vtc", "runs", fresh[0], "run.json")
	data, err := os.ReadFile(rec)
	if err != nil {
		return RunResult{}, err
	}
	var doc struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return RunResult{}, fmt.Errorf("%s: %w", rec, err)
	}
	return RunResult{Record: rec, Status: doc.Status}, nil
}

type unit struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
}

func check(e *Expect, path string) error {
	if e == nil {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc struct {
		Status   string `json:"status"`
		Tests    []unit `json:"tests"`
		Packages []unit `json:"packages"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	if e.Status != "" && doc.Status != e.Status {
		return fmt.Errorf("%s: status %s, want %s", path, doc.Status, e.Status)
	}
	got := map[string]string{}
	for _, u := range slices.Concat(doc.Packages, doc.Tests) {
		got[u.Name] = u.Outcome
	}
	for name, want := range e.Outcomes {
		if got[name] != want {
			return fmt.Errorf("%s: %s is %q, want %q", path, name, got[name], want)
		}
	}
	return nil
}
