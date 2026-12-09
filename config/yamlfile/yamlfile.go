// Package yamlfile reads and writes shinsoku.yml: strict YAML, unknown keys rejected, every gate validated before anything runs.
package yamlfile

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

	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/core/resource"
	"github.com/versatile-sh/shinsoku/port"
)

// Name is the file name of this format at the project root.
const Name = "shinsoku.yml"

// Format is the port.ConfigFormat of shinsoku.yml.
type Format struct{}

// File implements port.ConfigFormat.
func (Format) File() string { return Name }

// Parse implements port.ConfigFormat.
func (Format) Parse(path string, data []byte) (port.Config, error) { return Parse(path, data) }

// Encode implements port.ConfigFormat.
func (Format) Encode(cfg port.Config) ([]byte, error) { return Encode(cfg) }

// Starter implements port.ConfigFormat.
func (Format) Starter() []byte { return Starter() }

// Version is the only shinsoku.yml version this build reads and writes.
const Version = 1

type file struct {
	Version  int                `yaml:"version"`
	UI       *runnerKey         `yaml:"ui"`
	Affected *bool              `yaml:"affected"`
	First    *bool              `yaml:"failure-first"`
	Budget   *budgetDef         `yaml:"budget"`
	Gates    map[string]gateDef `yaml:"gates"`
}

type gateDef struct {
	Env    map[string]string `yaml:"env"`
	Steps  []stepDef         `yaml:"steps"`
	Always []string          `yaml:"always"`
	Trust  *trustDef         `yaml:"trust"`
	Cache  *cacheDef         `yaml:"cache"`
	Tools  []string          `yaml:"tools"`
}

type budgetDef struct {
	CPUs string `yaml:"cpus"`
	Mem  string `yaml:"mem"`
}

type cacheDef struct {
	IgnoreEnv []string `yaml:"ignore-env"`
}

type trustDef struct {
	Agreements int `yaml:"agreements"`
}

type stepDef struct {
	ID      string            `yaml:"id"`
	Run     commands          `yaml:"run"`
	Needs   []string          `yaml:"needs"`
	Locks   []string          `yaml:"locks"`
	Env     map[string]string `yaml:"env"`
	Dir     string            `yaml:"dir"`
	Timeout duration          `yaml:"timeout"`
	Isolate string            `yaml:"isolate"`
	Inputs  []string          `yaml:"inputs"`
	Select  *selectDef        `yaml:"select"`
	Split   *splitDef         `yaml:"split"`
	Outputs *runnerKey        `yaml:"outputs"`
	Cache   *runnerKey        `yaml:"cache"`
}

type selectDef port.Select

func (s *selectDef) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		s.By = n.Value
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: select must be a selector name or a mapping with by and its options", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i], n.Content[i+1]
		if key.Value == "by" {
			s.By = val.Value
			continue
		}
		var c commands
		if err := c.UnmarshalYAML(val); err != nil {
			return fmt.Errorf("line %d: select option %q must be a value or a list of values", val.Line, key.Value)
		}
		if s.Options == nil {
			s.Options = map[string][]string{}
		}
		s.Options[key.Value] = c
	}
	return nil
}

type splitDef port.Split

func (s *splitDef) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: split must be a mapping with by and target or shards", n.Line)
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i], n.Content[i+1]
		if seen[key.Value] {
			return fmt.Errorf("line %d: split has %s twice (fix: keep one)", key.Line, key.Value)
		}
		seen[key.Value] = true
		switch key.Value {
		case "by":
			s.By = val.Value
		case "target":
			var d duration
			if err := d.UnmarshalYAML(val); err != nil {
				return fmt.Errorf("line %d: split target %q is not a duration such as 2m", val.Line, val.Value)
			}
			s.Target = time.Duration(d)
		case "shards":
			if err := val.Decode(&s.Shards); err != nil {
				return fmt.Errorf("line %d: split shards must be a whole number", val.Line)
			}
		default:
			var c commands
			if err := c.UnmarshalYAML(val); err != nil {
				return fmt.Errorf("line %d: split option %q must be a value or a list of values", val.Line, key.Value)
			}
			if s.Options == nil {
				s.Options = map[string][]string{}
			}
			s.Options[key.Value] = c
		}
	}
	return nil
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

var unknownField = regexp.MustCompile(`line (\d+): field (\S+) not found in type yamlfile\.(\w+)`)

// Parse reads shinsoku.yml content; path is only used in messages. Any broken rule fails the whole file.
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
	if err := refuseRunnerKey(f.UI, "ui"); err != nil {
		return port.Config{}, wrap(path, err)
	}
	order, err := gateOrder(data)
	if err != nil {
		return port.Config{}, wrap(path, err)
	}
	cfg := port.Config{NoAffected: f.Affected != nil && !*f.Affected, NoFailureFirst: f.First != nil && !*f.First}
	if f.Budget != nil {
		if err := checkBudget(*f.Budget); err != nil {
			return port.Config{}, wrap(path, err)
		}
		cfg.Budget = port.Budget{CPUs: f.Budget.CPUs, Mem: f.Budget.Mem}
	}
	for _, name := range order {
		def := f.Gates[name]
		g := port.Gate{Name: name, Always: def.Always}
		if def.Trust != nil {
			g.Trust = def.Trust.Agreements
		}
		if def.Cache != nil {
			g.IgnoreEnv = def.Cache.IgnoreEnv
		}
		g.Tools = def.Tools
		for _, s := range def.Steps {
			step := port.Step{ID: s.ID, Run: s.Run, Needs: s.Needs, Locks: s.Locks, Env: plan.MergeEnv(f.Gates[name].Env, s.Env), Dir: strings.TrimSuffix(s.Dir, "/"), Timeout: time.Duration(s.Timeout), Isolate: s.Isolate, Inputs: s.Inputs}
			if s.Select != nil {
				sel := port.Select(*s.Select)
				step.Select = &sel
			}
			if s.Split != nil {
				sp := port.Split(*s.Split)
				step.Split = &sp
			}
			for key, node := range map[string]*runnerKey{"outputs": s.Outputs, "cache": s.Cache} {
				if err := refuseRunnerKey(node, key); err != nil {
					return port.Config{}, wrap(path, err)
				}
			}
			g.Steps = append(g.Steps, step)
		}
		if err := plan.ValidateFile(g, def.Trust != nil); err != nil {
			return port.Config{}, wrap(path, err)
		}
		cfg.Gates = append(cfg.Gates, g)
	}
	return cfg, nil
}

type runnerKey struct{ line int }

func (k *runnerKey) UnmarshalYAML(n *yaml.Node) error {
	k.line = n.Line
	return nil
}

func refuseRunnerKey(k *runnerKey, key string) error {
	if k == nil {
		return nil
	}
	return fmt.Errorf("line %d: %q belongs to the task runner (versatile-sh/shinsoku), not to vtc (fix: remove it)", k.line, key)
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
	case "trustDef":
		return "trust"
	case "cacheDef":
		return "cache"
	case "budgetDef":
		return "budget"
	default:
		return "file"
	}
}

func allowed(t string) string {
	switch t {
	case "stepDef":
		return "a step takes id, run, needs, locks, env, dir, timeout, isolate, inputs, select and split"
	case "gateDef":
		return "a gate takes env, steps, always, trust, cache and tools"
	case "cacheDef":
		return "cache takes ignore-env"
	case "budgetDef":
		return "budget takes cpus and mem"
	case "trustDef":
		return "trust takes agreements"
	default:
		return "the file takes version, affected, failure-first, budget and gates"
	}
}

func wrap(path string, err error) error {
	return fmt.Errorf("%s: %w", path, invalidError{err})
}

type invalidError struct{ err error }

func (e invalidError) Error() string        { return e.err.Error() }
func (e invalidError) Unwrap() error        { return e.err }
func (e invalidError) Is(target error) bool { return target == port.ErrInvalid }

// Encode writes cfg as shinsoku.yml with the schema modeline, steps in order, a single command as a scalar.
func Encode(cfg port.Config) ([]byte, error) {
	gates := &yaml.Node{Kind: yaml.MappingNode}
	for _, g := range cfg.Gates {
		steps := &yaml.Node{Kind: yaml.SequenceNode}
		for _, s := range g.Steps {
			steps.Content = append(steps.Content, stepNode(s))
		}
		pairs := []any{"steps", steps}
		if len(g.Always) > 0 {
			pairs = append(pairs, "always", flow(list(g.Always)))
		}
		if g.Trust > 0 {
			pairs = append(pairs, "trust", flow(mapping("agreements", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(g.Trust)})))
		}
		if len(g.IgnoreEnv) > 0 {
			pairs = append(pairs, "cache", flow(mapping("ignore-env", flow(list(g.IgnoreEnv)))))
		}
		if len(g.Tools) > 0 {
			pairs = append(pairs, "tools", list(g.Tools))
		}
		gates.Content = append(gates.Content, str(g.Name), mapping(pairs...))
	}
	head := []any{"version", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(Version)}}
	if cfg.NoAffected {
		head = append(head, "affected", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"})
	}
	if cfg.NoFailureFirst {
		head = append(head, "failure-first", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"})
	}
	if b := budgetNode(cfg.Budget); b != nil {
		head = append(head, "budget", b)
	}
	doc := mapping(append(head, "gates", gates)...)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return append([]byte(schemaLine), buf.Bytes()...), nil
}

const schemaLine = "# yaml-language-server: $schema=" + SchemaURL + "\n"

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
	if s.Isolate != "" {
		pairs = append(pairs, "isolate", str(s.Isolate))
	}
	if len(s.Inputs) > 0 {
		pairs = append(pairs, "inputs", flow(list(s.Inputs)))
	}
	if s.Select != nil {
		pairs = append(pairs, "select", selectNode(*s.Select))
	}
	if s.Split != nil {
		pairs = append(pairs, "split", splitNode(*s.Split))
	}
	return mapping(pairs...)
}

func selectNode(sel port.Select) *yaml.Node {
	if len(sel.Options) == 0 {
		return str(sel.By)
	}
	pairs := []any{"by", str(sel.By)}
	for _, k := range slices.Sorted(maps.Keys(sel.Options)) {
		pairs = append(pairs, k, flow(list(sel.Options[k])))
	}
	return mapping(pairs...)
}

func splitNode(sp port.Split) *yaml.Node {
	pairs := []any{"by", str(sp.By)}
	if sp.Target > 0 {
		pairs = append(pairs, "target", str(sp.Target.String()))
	}
	if sp.Shards > 0 {
		pairs = append(pairs, "shards", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprint(sp.Shards)})
	}
	for _, k := range slices.Sorted(maps.Keys(sp.Options)) {
		pairs = append(pairs, k, flow(list(sp.Options[k])))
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

// Starter is the commented shinsoku.yml written when no task runner is detected, with the schema modeline editors read.
func Starter() []byte {
	return []byte(schemaLine + starter)
}

const starter = `# shinsoku.yml: the steps of your project's check. Reference: README, "shinsoku.yml reference".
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

func checkBudget(b budgetDef) error {
	if b.CPUs != "" {
		if _, err := resource.ParseCPUs(b.CPUs); err != nil {
			return fmt.Errorf("budget: cpus %w", err)
		}
	}
	if b.Mem != "" {
		if _, err := resource.ParseMem(b.Mem); err != nil {
			return fmt.Errorf("budget: mem %w", err)
		}
	}
	return nil
}

func budgetNode(b port.Budget) *yaml.Node {
	var pairs []any
	if b.CPUs != "" {
		pairs = append(pairs, "cpus", str(b.CPUs))
	}
	if b.Mem != "" {
		pairs = append(pairs, "mem", str(b.Mem))
	}
	if len(pairs) == 0 {
		return nil
	}
	return flow(mapping(pairs...))
}
