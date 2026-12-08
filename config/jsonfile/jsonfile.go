// Package jsonfile reads and writes shinsoku.json, shaped like turbo.json: one gate named check whose tasks are its steps.
package jsonfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/port"
)

// Name is the file name of this format at the project root.
const Name = "shinsoku.json"

// Gate is the name of the one gate a shinsoku.json holds.
const Gate = "check"

// Format is the port.ConfigFormat of shinsoku.json.
type Format struct{}

// File implements port.ConfigFormat.
func (Format) File() string { return Name }

// Parse implements port.ConfigFormat.
func (Format) Parse(path string, data []byte) (port.Config, error) { return Parse(path, data) }

// Encode implements port.ConfigFormat.
func (Format) Encode(cfg port.Config) ([]byte, error) { return Encode(cfg) }

// Starter implements port.ConfigFormat.
func (Format) Starter() []byte { return Starter() }

var topKeys = []string{"$schema", "tasks", "globalDependencies", "globalEnv", "env", "trust", "cache", "tools", "ui", "affected"}

var taskKeys = []string{"command", "dependsOn", "inputs", "outputs", "cache", "env", "dir", "locks", "isolate", "timeout", "split", "select"}

// Parse reads shinsoku.json content; path is only used in messages. Any broken rule fails the whole file.
func Parse(path string, data []byte) (port.Config, error) {
	g, ui, err := parse(data)
	if err != nil {
		return port.Config{}, fmt.Errorf("%s: %w", path, invalidError{err})
	}
	affected := true
	top, _, _ := object(data, "the file", topKeys, "")
	if err := decode(top["affected"], &affected, "affected", "true or false"); err != nil {
		return port.Config{}, fmt.Errorf("%s: %w", path, invalidError{err})
	}
	return port.Config{Gates: []port.Gate{g}, UI: ui, NoAffected: !affected}, nil
}

func parse(data []byte) (port.Gate, string, error) {
	top, _, err := object(data, "the file", topKeys, "the file takes $schema, tasks, globalDependencies, globalEnv (or env), trust, cache, tools, ui and affected")
	if err != nil {
		return port.Gate{}, "", err
	}
	var ui string
	if err := decode(top["ui"], &ui, "ui", "stream or tui"); err != nil {
		return port.Gate{}, "", err
	}
	if err := plan.ValidateUI(ui); err != nil {
		return port.Gate{}, "", err
	}
	g := port.Gate{Name: Gate}
	if err := decode(top["globalDependencies"], &g.Always, "globalDependencies", "a list of globs"); err != nil {
		return port.Gate{}, "", err
	}
	env, err := gateEnv(top)
	if err != nil {
		return port.Gate{}, "", err
	}
	trustSet := top["trust"] != nil
	if trustSet {
		if g.Trust, err = trust(top["trust"]); err != nil {
			return port.Gate{}, "", err
		}
	}
	if top["cache"] != nil {
		if g.Cache, err = cacheConfig(top["cache"]); err != nil {
			return port.Gate{}, "", err
		}
	}
	if err := decode(top["tools"], &g.Tools, "tools", "a list of commands"); err != nil {
		return port.Gate{}, "", err
	}
	if top["tasks"] == nil {
		return port.Gate{}, "", errors.New(`no tasks (fix: add "tasks": {"test": {"command": "go test ./..."}})`)
	}
	tasks, order, err := object(top["tasks"], "tasks", nil, "")
	if err != nil {
		return port.Gate{}, "", err
	}
	for _, id := range order {
		s, err := task(id, tasks[id])
		if err != nil {
			return port.Gate{}, "", err
		}
		s.Env = plan.MergeEnv(env, s.Env)
		g.Steps = append(g.Steps, s)
	}
	if err := plan.ValidateFile(g, trustSet); err != nil {
		return port.Gate{}, "", err
	}
	return g, ui, nil
}

func gateEnv(top map[string]json.RawMessage) (map[string]string, error) {
	if top["globalEnv"] != nil && top["env"] != nil {
		return nil, errors.New("both globalEnv and env are set (fix: keep one; they mean the same: variables every task gets)")
	}
	key := "globalEnv"
	if top["env"] != nil {
		key = "env"
	}
	return envMap(top[key], key)
}

func trust(raw json.RawMessage) (int, error) {
	var t struct {
		Agreements *int `json:"agreements"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil || t.Agreements == nil {
		return 0, errors.New(`trust must be {"agreements": N} (fix: set "trust": {"agreements": 30}, or remove it to never narrow)`)
	}
	return *t.Agreements, nil
}

func cacheConfig(raw json.RawMessage) (*port.CacheConfig, error) {
	var c struct {
		Agreements *int     `json:"agreements"`
		Store      string   `json:"store"`
		IgnoreEnv  []string `json:"ignore-env"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || c.Agreements == nil {
		return nil, errors.New(`cache must be {"agreements": N} with optional "store" and "ignore-env" (fix: set "cache": {"agreements": 20}, or remove it to turn caching off)`)
	}
	if *c.Agreements < 1 {
		return nil, fmt.Errorf(`cache has agreements %d (fix: set "cache": {"agreements": 20}, at least 1, or remove cache to turn caching off)`, *c.Agreements)
	}
	return &port.CacheConfig{Agreements: *c.Agreements, Store: c.Store, IgnoreEnv: c.IgnoreEnv}, nil
}

func task(id string, raw json.RawMessage) (port.Step, error) {
	where := fmt.Sprintf("task %q", id)
	fields, _, err := object(raw, where, taskKeys, "a task takes command, dependsOn, inputs, outputs, cache, env, dir, locks, isolate, timeout, split and select")
	if err != nil {
		return port.Step{}, err
	}
	s := port.Step{ID: id}
	if s.Run, err = strings1(fields["command"], where+" command", "a command or a list of commands"); err != nil {
		return port.Step{}, err
	}
	if err := decode(fields["dependsOn"], &s.Needs, where+" dependsOn", "a list of task names"); err != nil {
		return port.Step{}, err
	}
	for _, n := range s.Needs {
		if err := dependency(id, n); err != nil {
			return port.Step{}, err
		}
	}
	if err := decode(fields["inputs"], &s.Inputs, where+" inputs", "a list of globs"); err != nil {
		return port.Step{}, err
	}
	if slices.ContainsFunc(s.Inputs, func(in string) bool { return strings.Contains(in, "$TURBO_") }) {
		return port.Step{}, fmt.Errorf(`%s inputs holds a $TURBO_ marker, which has no meaning here (fix: list globs; a task without inputs is reached by every change)`, where)
	}
	if fields["outputs"] != nil {
		s.Outputs, s.OutputsSet = []string{}, true
		if err := decode(fields["outputs"], &s.Outputs, where+" outputs", "a list of globs"); err != nil {
			return port.Step{}, err
		}
	}
	cache := true
	if err := decode(fields["cache"], &cache, where+" cache", "true or false"); err != nil {
		return port.Step{}, err
	}
	s.NoCache = !cache
	if s.Env, err = envMap(fields["env"], where+" env"); err != nil {
		return port.Step{}, err
	}
	if err := decode(fields["dir"], &s.Dir, where+" dir", "a directory relative to the project root"); err != nil {
		return port.Step{}, err
	}
	s.Dir = strings.TrimSuffix(s.Dir, "/")
	if err := decode(fields["locks"], &s.Locks, where+" locks", "a list of lock names"); err != nil {
		return port.Step{}, err
	}
	if err := decode(fields["isolate"], &s.Isolate, where+" isolate", `"worktree"`); err != nil {
		return port.Step{}, err
	}
	if s.Timeout, err = duration(fields["timeout"], where+" timeout"); err != nil {
		return port.Step{}, err
	}
	if fields["select"] != nil {
		if s.Select, err = selectOf(fields["select"], where); err != nil {
			return port.Step{}, err
		}
	}
	if fields["split"] != nil {
		if s.Split, err = splitOf(fields["split"], where); err != nil {
			return port.Step{}, err
		}
	}
	return s, nil
}

func dependency(id, need string) error {
	switch {
	case strings.HasPrefix(need, "^"):
		return fmt.Errorf(`task %q dependsOn %q: "^" means the task in the workspace packages a package depends on, and a Go project here has no workspace packages (fix: name a task of this file, "%s")`, id, need, strings.TrimPrefix(need, "^"))
	case strings.Contains(need, "#"):
		return fmt.Errorf(`task %q dependsOn %q: "package#task" names a task of a workspace package, and a Go project here has none (fix: name a task of this file)`, id, need)
	}
	return nil
}

func selectOf(raw json.RawMessage, where string) (*port.Select, error) {
	var by string
	if json.Unmarshal(raw, &by) == nil {
		return &port.Select{By: by}, nil
	}
	by, opts, err := options(raw, where+" select", nil)
	if err != nil {
		return nil, err
	}
	return &port.Select{By: by, Options: opts}, nil
}

func splitOf(raw json.RawMessage, where string) (*port.Split, error) {
	sp := &port.Split{}
	by, opts, err := options(raw, where+" split", func(key string, val json.RawMessage) (bool, error) {
		switch key {
		case "target":
			d, err := duration(val, where+" split target")
			sp.Target = d
			return true, err
		case "shards":
			if err := json.Unmarshal(val, &sp.Shards); err != nil {
				return true, fmt.Errorf("%s split shards must be a whole number", where)
			}
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	sp.By, sp.Options = by, opts
	return sp, nil
}

func options(raw json.RawMessage, where string, own func(string, json.RawMessage) (bool, error)) (string, map[string][]string, error) {
	fields, order, err := object(raw, where, nil, "")
	if err != nil {
		return "", nil, err
	}
	var by string
	var opts map[string][]string
	for _, key := range order {
		val := fields[key]
		if key == "by" {
			if err := json.Unmarshal(val, &by); err != nil {
				return "", nil, fmt.Errorf("%s by must be a name", where)
			}
			continue
		}
		if own != nil {
			done, err := own(key, val)
			if err != nil {
				return "", nil, err
			}
			if done {
				continue
			}
		}
		v, err := optionValue(val)
		if err != nil {
			return "", nil, fmt.Errorf("%s option %q must be a value, a list of values or true or false", where, key)
		}
		if opts == nil {
			opts = map[string][]string{}
		}
		opts[key] = v
	}
	return by, opts, nil
}

func optionValue(raw json.RawMessage) ([]string, error) {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return []string{strconv.FormatBool(b)}, nil
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return []string{n.String()}, nil
	}
	return strings1(raw, "", "")
}

func strings1(raw json.RawMessage, where, want string) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%s must be %s", where, want)
	}
	return list, nil
}

func envMap(raw json.RawMessage, where string) (map[string]string, error) {
	if raw == nil {
		return nil, nil
	}
	var names []string
	if json.Unmarshal(raw, &names) == nil {
		return nil, fmt.Errorf(`%s is a list of names, as in turbo.json; here it holds the values a step gets (fix: {"NAME": "value"}; a variable already in the environment needs no entry)`, where)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf(`%s must map names to string values, for example {"CGO_ENABLED": "0"}`, where)
	}
	return m, nil
}

func duration(raw json.RawMessage, where string) (time.Duration, error) {
	if raw == nil {
		return 0, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0, fmt.Errorf(`%s must be a duration such as "90s" or "30m"`, where)
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf(`%s %q is not a duration such as "90s" or "30m"`, where, text)
	}
	return d, nil
}

func decode(raw json.RawMessage, into any, where, want string) error {
	if raw == nil {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("%s must be %s", where, want)
	}
	return nil
}

func object(raw json.RawMessage, where string, allowed []string, fix string) (map[string]json.RawMessage, []string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, nil, fmt.Errorf("%s must be a JSON object", where)
	}
	fields := map[string]json.RawMessage{}
	var order []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", where, err)
		}
		key, _ := t.(string)
		if allowed != nil && !slices.Contains(allowed, key) {
			return nil, nil, fmt.Errorf("unknown key %q in %s (fix: %s)", key, where, fix)
		}
		if _, dup := fields[key]; dup {
			return nil, nil, fmt.Errorf("%s has %q twice (fix: keep one)", where, key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, nil, fmt.Errorf("%s, key %q: %w", where, key, err)
		}
		fields[key] = val
		order = append(order, key)
	}
	if _, err := dec.Token(); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", where, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, nil, fmt.Errorf("%s has content after its closing brace", where)
	}
	return fields, order, nil
}

type invalidError struct{ err error }

func (e invalidError) Error() string        { return e.err.Error() }
func (e invalidError) Unwrap() error        { return e.err }
func (e invalidError) Is(target error) bool { return target == port.ErrInvalid }

type pair struct {
	key string
	val any
}

type ordered []pair

func (o ordered) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, err := marshal(p.key)
		if err != nil {
			return nil, err
		}
		v, err := marshal(p.val)
		if err != nil {
			return nil, err
		}
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// Encode writes cfg as shinsoku.json: its one gate's steps as tasks in order, a single command as a string.
func Encode(cfg port.Config) ([]byte, error) {
	if len(cfg.Gates) != 1 {
		return nil, fmt.Errorf("%s holds exactly one gate, and %d were given (fix: write shinsoku.yml, which holds several): %w", Name, len(cfg.Gates), port.ErrInvalid)
	}
	g := cfg.Gates[0]
	var doc ordered
	if cfg.UI != "" {
		doc = append(doc, pair{"ui", cfg.UI})
	}
	if cfg.NoAffected {
		doc = append(doc, pair{"affected", false})
	}
	if len(g.Always) > 0 {
		doc = append(doc, pair{"globalDependencies", g.Always})
	}
	if g.Trust > 0 {
		doc = append(doc, pair{"trust", ordered{{"agreements", g.Trust}}})
	}
	if g.Cache != nil {
		c := ordered{{"agreements", g.Cache.Agreements}}
		if g.Cache.Store != "" {
			c = append(c, pair{"store", g.Cache.Store})
		}
		if len(g.Cache.IgnoreEnv) > 0 {
			c = append(c, pair{"ignore-env", g.Cache.IgnoreEnv})
		}
		doc = append(doc, pair{"cache", c})
	}
	if len(g.Tools) > 0 {
		doc = append(doc, pair{"tools", g.Tools})
	}
	tasks := ordered{}
	for _, s := range g.Steps {
		tasks = append(tasks, pair{s.ID, taskOf(s)})
	}
	doc = append(doc, pair{"tasks", tasks})
	compact, err := marshal(doc)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func taskOf(s port.Step) ordered {
	var t ordered
	if len(s.Run) == 1 {
		t = append(t, pair{"command", s.Run[0]})
	} else {
		t = append(t, pair{"command", s.Run})
	}
	if len(s.Needs) > 0 {
		t = append(t, pair{"dependsOn", s.Needs})
	}
	if s.Dir != "" {
		t = append(t, pair{"dir", s.Dir})
	}
	if len(s.Env) > 0 {
		env := ordered{}
		for _, k := range slices.Sorted(maps.Keys(s.Env)) {
			env = append(env, pair{k, s.Env[k]})
		}
		t = append(t, pair{"env", env})
	}
	if len(s.Locks) > 0 {
		t = append(t, pair{"locks", s.Locks})
	}
	if s.Timeout > 0 {
		t = append(t, pair{"timeout", s.Timeout.String()})
	}
	if s.Isolate != "" {
		t = append(t, pair{"isolate", s.Isolate})
	}
	if len(s.Inputs) > 0 {
		t = append(t, pair{"inputs", s.Inputs})
	}
	if s.OutputsSet {
		t = append(t, pair{"outputs", s.Outputs})
	}
	if s.NoCache {
		t = append(t, pair{"cache", false})
	}
	if s.Select != nil {
		if len(s.Select.Options) == 0 {
			t = append(t, pair{"select", s.Select.By})
		} else {
			t = append(t, pair{"select", withOptions(ordered{{"by", s.Select.By}}, s.Select.Options)})
		}
	}
	if s.Split != nil {
		sp := ordered{{"by", s.Split.By}}
		if s.Split.Target > 0 {
			sp = append(sp, pair{"target", s.Split.Target.String()})
		}
		if s.Split.Shards > 0 {
			sp = append(sp, pair{"shards", s.Split.Shards})
		}
		t = append(t, pair{"split", withOptions(sp, s.Split.Options)})
	}
	return t
}

func withOptions(o ordered, opts map[string][]string) ordered {
	for _, k := range slices.Sorted(maps.Keys(opts)) {
		if len(opts[k]) == 1 {
			o = append(o, pair{k, opts[k][0]})
			continue
		}
		o = append(o, pair{k, opts[k]})
	}
	return o
}

// Starter is the shinsoku.json written when no task runner is detected.
func Starter() []byte {
	g := port.Gate{Name: Gate, Steps: []port.Step{
		{ID: "build", Run: []string{`echo "replace with your build command"`}},
		{ID: "lint", Run: []string{`echo "replace with your lint command"`}, Needs: []string{"build"}},
		{ID: "test", Run: []string{`echo "replace with your test command"`}, Needs: []string{"build"}, Timeout: 30 * time.Minute},
	}}
	data, err := Encode(port.Config{Gates: []port.Gate{g}})
	if err != nil {
		panic(err)
	}
	return data
}
