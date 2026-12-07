// Package gatefile reads and writes gate.yml: strict YAML, unknown keys rejected, every gate validated before anything runs.
package gatefile

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/versatile-sh/gate-engine/core/plan"
	"github.com/versatile-sh/gate-engine/port"
)

// Name is the file name gate looks for at the project root.
const Name = "gate.yml"

// Version is the only gate.yml version this build reads and writes.
const Version = 1

type file struct {
	Version int                `yaml:"version"`
	Gates   map[string]gateDef `yaml:"gates"`
}

type gateDef struct {
	Steps []stepDef `yaml:"steps"`
}

type stepDef struct {
	ID      string            `yaml:"id"`
	Run     commands          `yaml:"run"`
	Needs   []string          `yaml:"needs"`
	Locks   []string          `yaml:"locks"`
	Env     map[string]string `yaml:"env"`
	Dir     string            `yaml:"dir"`
	Timeout duration          `yaml:"timeout"`
}

type commands []string

func (c *commands) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*c = commands{n.Value}
		return nil
	case yaml.SequenceNode:
		var list []string
		if err := n.Decode(&list); err != nil {
			return err
		}
		*c = list
		return nil
	default:
		return fmt.Errorf("line %d: run must be a command or a list of commands", n.Line)
	}
}

type duration time.Duration

func (d *duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: timeout %q is not a duration such as 90s or 30m", n.Line, n.Value)
	}
	*d = duration(v)
	return nil
}

var unknownField = regexp.MustCompile(`line (\d+): field (\S+) not found in type gatefile\.(\w+)`)

// Parse reads gate.yml content; path is only used in messages. Any broken rule fails the whole file.
func Parse(path string, data []byte) (port.Config, error) {
	var f file
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return port.Config{}, wrap(path, explain(err))
	}
	if f.Version != Version {
		return port.Config{}, wrap(path, fmt.Errorf("version is %d (fix: set version: %d)", f.Version, Version))
	}
	if len(f.Gates) == 0 {
		return port.Config{}, wrap(path, errors.New("no gates (fix: add a gate under gates:, for example check:)"))
	}
	order, err := gateOrder(data)
	if err != nil {
		return port.Config{}, wrap(path, err)
	}
	var cfg port.Config
	for _, name := range order {
		g := port.Gate{Name: name}
		for _, s := range f.Gates[name].Steps {
			g.Steps = append(g.Steps, port.Step{ID: s.ID, Run: s.Run, Needs: s.Needs, Locks: s.Locks, Env: s.Env, Dir: strings.TrimSuffix(s.Dir, "/"), Timeout: time.Duration(s.Timeout)})
		}
		if err := plan.Validate(g); err != nil {
			return port.Config{}, wrap(path, err)
		}
		cfg.Gates = append(cfg.Gates, g)
	}
	return cfg, nil
}

func gateOrder(data []byte) ([]string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "gates" {
			continue
		}
		gates := root.Content[i+1]
		var out []string
		for j := 0; j+1 < len(gates.Content); j += 2 {
			out = append(out, gates.Content[j].Value)
		}
		return out, nil
	}
	return nil, errors.New("no gates")
}

func explain(err error) error {
	var te *yaml.TypeError
	if !errors.As(err, &te) {
		return err
	}
	msgs := make([]string, 0, len(te.Errors))
	for _, e := range te.Errors {
		if m := unknownField.FindStringSubmatch(e); m != nil {
			msgs = append(msgs, fmt.Sprintf("line %s: unknown key %q in a %s (fix: %s)", m[1], m[2], kind(m[3]), allowed(m[3])))
			continue
		}
		msgs = append(msgs, e)
	}
	return errors.New(strings.Join(msgs, "; "))
}

func kind(t string) string {
	switch t {
	case "stepDef":
		return "step"
	case "gateDef":
		return "gate"
	default:
		return "file"
	}
}

func allowed(t string) string {
	switch t {
	case "stepDef":
		return "a step takes id, run, needs, locks, env, dir and timeout"
	case "gateDef":
		return "a gate takes steps"
	default:
		return "the file takes version and gates"
	}
}

func wrap(path string, err error) error {
	return fmt.Errorf("%s: %w", path, invalidError{err})
}

type invalidError struct{ err error }

func (e invalidError) Error() string        { return e.err.Error() }
func (e invalidError) Unwrap() error        { return e.err }
func (e invalidError) Is(target error) bool { return target == port.ErrInvalid }

// Encode writes cfg as gate.yml, steps in order, a single command as a scalar.
func Encode(cfg port.Config) ([]byte, error) {
	gates := &yaml.Node{Kind: yaml.MappingNode}
	for _, g := range cfg.Gates {
		steps := &yaml.Node{Kind: yaml.SequenceNode}
		for _, s := range g.Steps {
			steps.Content = append(steps.Content, stepNode(s))
		}
		gates.Content = append(gates.Content, str(g.Name), mapping("steps", steps))
	}
	doc := mapping("version", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(Version)}, "gates", gates)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func stepNode(s port.Step) *yaml.Node {
	pairs := []any{"id", str(s.ID)}
	if len(s.Run) == 1 {
		pairs = append(pairs, "run", str(s.Run[0]))
	} else {
		pairs = append(pairs, "run", list(s.Run))
	}
	if len(s.Needs) > 0 {
		pairs = append(pairs, "needs", flow(list(s.Needs)))
	}
	if len(s.Locks) > 0 {
		pairs = append(pairs, "locks", flow(list(s.Locks)))
	}
	if s.Dir != "" {
		pairs = append(pairs, "dir", str(s.Dir))
	}
	if len(s.Env) > 0 {
		env := &yaml.Node{Kind: yaml.MappingNode}
		for _, k := range slices.Sorted(maps.Keys(s.Env)) {
			v := str(s.Env[k])
			v.Style = yaml.DoubleQuotedStyle
			env.Content = append(env.Content, str(k), v)
		}
		pairs = append(pairs, "env", env)
	}
	if s.Timeout > 0 {
		pairs = append(pairs, "timeout", str(s.Timeout.String()))
	}
	return mapping(pairs...)
}

func mapping(pairs ...any) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	for i := 0; i+1 < len(pairs); i += 2 {
		n.Content = append(n.Content, str(pairs[i].(string)), pairs[i+1].(*yaml.Node))
	}
	return n
}

func str(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

func list(vs []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode}
	for _, v := range vs {
		n.Content = append(n.Content, str(v))
	}
	return n
}

func flow(n *yaml.Node) *yaml.Node {
	n.Style = yaml.FlowStyle
	return n
}

// Starter is the commented gate.yml written when no task runner is detected.
func Starter() []byte {
	return []byte(starter)
}

const starter = `# gate.yml: the steps of your project's check. Reference: README, "gate.yml reference".
version: 1
gates:
  check:
    steps:
      # A step runs its commands in order through sh -c and stops at the first failure.
      - id: build
        run: echo "replace with your build command"
      # needs: ids that must pass first; a step whose need failed is skipped.
      - id: lint
        run: echo "replace with your lint command"
        needs: [build]
      # locks: named resources; two steps sharing a lock never run together.
      # run may be a list; dir is relative to this file; timeout kills the whole process group.
      - id: test
        run:
          - echo "replace with your test command"
        needs: [build]
        timeout: 30m
`
