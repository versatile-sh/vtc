package yamlfile

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

var testNames = Names{Splitters: []string{"cypress", "gotest", "playwright", "spec"}, Selectors: []string{"gotest", "playwright"}}

func schemaDoc(t *testing.T) map[string]any {
	t.Helper()
	data, err := Schema(testNames)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func conforms(t *testing.T, schema map[string]any, yml string) []string {
	t.Helper()
	var v any
	if err := yaml.Unmarshal([]byte(yml), &v); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, yml)
	}
	return validate(schema, v, "$")
}

func validate(s map[string]any, v any, path string) []string {
	var out []string
	fail := func(format string, a ...any) { out = append(out, path+": "+fmt.Sprintf(format, a...)) }
	if t, ok := s["type"]; ok && !typeMatches(t, v) {
		fail("is %T, want %v", v, t)
		return out
	}
	if e, ok := s["enum"].([]any); ok && !slices.ContainsFunc(e, func(x any) bool { return fmt.Sprint(x) == fmt.Sprint(v) }) {
		fail("%v is not one of %v", v, e)
	}
	if p, ok := s["pattern"].(string); ok {
		if str, isStr := v.(string); isStr && !regexp.MustCompile(p).MatchString(str) {
			fail("%q does not match %s", str, p)
		}
	}
	if m, ok := s["minimum"]; ok {
		if f, isNum := asFloat(v); isNum && f < mustFloat(m) {
			fail("%v is below %v", v, m)
		}
	}
	if n, ok := s["not"].(map[string]any); ok && len(validate(n, v, path)) == 0 {
		fail("matches a forbidden shape")
	}
	if alts, ok := s["oneOf"].([]any); ok {
		matched := 0
		for _, a := range alts {
			if len(validate(a.(map[string]any), v, path)) == 0 {
				matched++
			}
		}
		if matched != 1 {
			fail("matches %d of the oneOf shapes", matched)
		}
	}
	if alts, ok := s["anyOf"].([]any); ok && !slices.ContainsFunc(alts, func(a any) bool { return len(validate(a.(map[string]any), v, path)) == 0 }) {
		fail("matches none of anyOf")
	}
	switch x := v.(type) {
	case map[string]any:
		out = append(out, validateObject(s, x, path)...)
	case []any:
		if items, ok := s["items"].(map[string]any); ok {
			for i, e := range x {
				out = append(out, validate(items, e, fmt.Sprintf("%s[%d]", path, i))...)
			}
		}
	}
	return out
}

func validateObject(s map[string]any, x map[string]any, path string) []string {
	var out []string
	if req, ok := s["required"].([]any); ok {
		for _, r := range req {
			if _, present := x[r.(string)]; !present {
				out = append(out, path+": missing "+r.(string))
			}
		}
	}
	props, _ := s["properties"].(map[string]any)
	for k, e := range x {
		sub, known := props[k].(map[string]any)
		if known {
			out = append(out, validate(sub, e, path+"."+k)...)
			continue
		}
		switch extra := s["additionalProperties"].(type) {
		case bool:
			if !extra {
				out = append(out, path+": unknown key "+k)
			}
		case map[string]any:
			out = append(out, validate(extra, e, path+"."+k)...)
		}
	}
	return out
}

func mustFloat(v any) float64 {
	f, _ := asFloat(v)
	return f
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func typeMatches(t any, v any) bool {
	if list, ok := t.([]any); ok {
		return slices.ContainsFunc(list, func(x any) bool { return typeMatches(x, v) })
	}
	f, isNum := asFloat(v)
	switch t {
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		return isNum
	case "integer":
		return isNum && f == math.Trunc(f)
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	}
	return false
}

func props(n map[string]any) map[string]any { return n["properties"].(map[string]any) }

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

type scope struct {
	kind     string
	template string
	node     func(root map[string]any) map[string]any
}

const tail = "gates: {check: {steps: [{id: a, run: x}]}}\n"

var scopes = []scope{
	{"file", "version: 1\n%s: ~\n" + tail, func(r map[string]any) map[string]any { return r }},
	{"budgetDef", "version: 1\nbudget: {%s: ~}\n" + tail, func(r map[string]any) map[string]any { return props(r)["budget"].(map[string]any) }},
	{"gateDef", "version: 1\ngates: {check: {%s: ~, steps: [{id: a, run: x}]}}\n", func(r map[string]any) map[string]any {
		return props(r)["gates"].(map[string]any)["additionalProperties"].(map[string]any)
	}},
	{"trustDef", "version: 1\ngates: {check: {trust: {%s: 3}, steps: [{id: a, run: x}]}}\n", func(r map[string]any) map[string]any {
		return props(props(r)["gates"].(map[string]any)["additionalProperties"].(map[string]any))["trust"].(map[string]any)
	}},
	{"cacheDef", "version: 1\ngates: {check: {cache: {%s: []}, steps: [{id: a, run: x}]}}\n", func(r map[string]any) map[string]any {
		return props(props(r)["gates"].(map[string]any)["additionalProperties"].(map[string]any))["cache"].(map[string]any)
	}},
	{"stepDef", "version: 1\ngates: {check: {steps: [{id: a, run: x, %s: ~}]}}\n", func(r map[string]any) map[string]any {
		g := props(r)["gates"].(map[string]any)["additionalProperties"].(map[string]any)
		return props(g)["steps"].(map[string]any)["items"].(map[string]any)
	}},
}

var takes = regexp.MustCompile(`takes (.*)$`)

func allowedKeys(kind string) []string {
	words := strings.NewReplacer(" and ", ", ").Replace(takes.FindStringSubmatch(allowed(kind))[1])
	keys := strings.Split(words, ", ")
	slices.Sort(keys)
	return keys
}

func TestEveryKeyOfTheLoaderIsInTheSchemaAndTheReverse(t *testing.T) {
	root := schemaDoc(t)
	for _, sc := range scopes {
		t.Run(sc.kind, func(t *testing.T) {
			schemaKeys := keysOf(props(sc.node(root)))
			if hinted := allowedKeys(sc.kind); !slices.Equal(schemaKeys, hinted) {
				t.Errorf("schema keys %v, the loader's own list of keys says %v", schemaKeys, hinted)
			}
			for _, k := range schemaKeys {
				_, err := Parse("vtc.yml", []byte(fmt.Sprintf(sc.template, k)))
				if err != nil && strings.Contains(err.Error(), "unknown key") {
					t.Errorf("the schema lists %q but the loader rejects it: %v", k, err)
				}
			}
			_, err := Parse("vtc.yml", []byte(fmt.Sprintf(sc.template, "zz-not-a-key")))
			if err == nil || !strings.Contains(err.Error(), "unknown key") {
				t.Errorf("the probe is blind: %v", err)
			}
		})
	}
}

func TestSchemaDescribesEveryKeyAndValue(t *testing.T) {
	root := schemaDoc(t)
	for _, sc := range scopes {
		for k, v := range props(sc.node(root)) {
			if d, _ := v.(map[string]any)["description"].(string); d == "" {
				t.Errorf("%s.%s has no description", sc.kind, k)
			}
		}
	}
	step := props(scopeNode(root, "stepDef"))
	for _, name := range []string{"select", "split"} {
		if !strings.Contains(fmt.Sprint(step[name]), "gotest") || !strings.Contains(fmt.Sprint(step[name]), "playwright") {
			t.Errorf("%s does not list the registered names: %v", name, step[name])
		}
	}
}

func scopeNode(root map[string]any, kind string) map[string]any {
	for _, s := range scopes {
		if s.kind == kind {
			return s.node(root)
		}
	}
	return nil
}

func TestRunnerKeysAreNotInTheSchemaAndTheLoaderRefusesThem(t *testing.T) {
	root := schemaDoc(t)
	if _, ok := props(root)["ui"]; ok {
		t.Error("ui is a runner key and must not be offered")
	}
	step := props(scopeNode(root, "stepDef"))
	for _, k := range []string{"outputs", "cache"} {
		if _, ok := step[k]; ok {
			t.Errorf("step %s is a runner key and must not be offered", k)
		}
		_, err := Parse("vtc.yml", []byte(fmt.Sprintf("version: 1\ngates: {check: {steps: [{id: a, run: x, %s: {}}]}}\n", k)))
		if err == nil || !strings.Contains(err.Error(), "belongs to the task runner") {
			t.Errorf("%s: %v", k, err)
		}
	}
}

var readmeExample = regexp.MustCompile("(?s)```yaml\n(version: 1\n.*?)```")

func TestExamplesConformToTheSchema(t *testing.T) {
	root := schemaDoc(t)
	examples := map[string]string{"starter": string(Starter()), "test example": splitExampleForSchema, "selection": selectionExampleForSchema}
	for _, doc := range []struct {
		name  string
		holds int
	}{{"README.md", 3}, {"docs/spec-runners.md", 7}} {
		text, err := os.ReadFile("../../../" + doc.name)
		if err != nil {
			t.Fatal(err)
		}
		blocks := readmeExample.FindAllStringSubmatch(string(text), -1)
		if len(blocks) < doc.holds {
			t.Fatalf("found %d examples, %s holds at least %d", len(blocks), doc.name, doc.holds)
		}
		for i, m := range blocks {
			examples[fmt.Sprintf("%s block %d", doc.name, i+1)] = m[1]
		}
	}
	for name, yml := range examples {
		if _, err := Parse("vtc.yml", []byte(yml)); err != nil {
			t.Errorf("%s: the loader rejects it: %v", name, err)
		}
		if problems := conforms(t, root, yml); len(problems) > 0 {
			t.Errorf("%s: %v\n%s", name, problems, yml)
		}
	}
}

func TestEncodedConfigurationConformsToTheSchema(t *testing.T) {
	cfg, err := Parse("vtc.yml", []byte(splitExampleForSchema+"budget: {cpus: 3.5, mem: 4G}\n"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "# yaml-language-server: $schema="+SchemaURL+"\n") {
		t.Errorf("no modeline:\n%s", data)
	}
	if problems := conforms(t, schemaDoc(t), string(data)); len(problems) > 0 {
		t.Errorf("%v\n%s", problems, data)
	}
}

const splitExampleForSchema = `version: 1
gates:
  check:
    env: {GOWORK: "off"}
    steps:
      - id: test
        run: go test -race -count=1 -timeout 75m ./...
        isolate: worktree
        timeout: 1h30m
        select: {by: gotest, flags: "-race", packages: ["./a/...", "./b/..."]}
        split:
          by: gotest
          shards: 4
          tests: true
          binaries: reuse
          min: 0s
          flags: "-race -count=1 -timeout 75m"
`

const selectionExampleForSchema = `version: 1
affected: false
gates:
  check:
    always: [go.work, "tools/**"]
    trust: {agreements: 30}
    cache: {ignore-env: ["CI_*"]}
    tools: ["go version"]
    steps:
      - id: docs
        run: mise run docs
        inputs: ["docs/**", "!docs/drafts/**"]
        locks: [gocache]
        dir: sub/dir
`

func TestSchemaRefusesWhatTheLoaderRefuses(t *testing.T) {
	root := schemaDoc(t)
	step := func(extra string) string {
		return "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n" + extra
	}
	cases := map[string]string{
		"unknown step key":         step("        need: [b]\n"),
		"unknown gate key":         "version: 1\ngates:\n  check:\n    stepz: []\n    steps: [{id: a, run: x}]\n",
		"unknown top key":          "version: 1\ngate: {}\ngates: {check: {steps: [{id: a, run: x}]}}\n",
		"wrong version":            "version: 2\ngates: {check: {steps: [{id: a, run: x}]}}\n",
		"no gates":                 "version: 1\n",
		"timeout not a duration":   step("        timeout: soon\n"),
		"bad isolate":              step("        isolate: container\n"),
		"split without size":       step("        split: {by: gotest}\n"),
		"split with both sizes":    step("        split: {by: gotest, target: 2m, shards: 3}\n"),
		"split without by":         step("        split: {shards: 3}\n"),
		"split target not a time":  step("        split: {by: gotest, target: soon}\n"),
		"split by an unknown name": step("        split: {by: nope, shards: 3}\n"),
		"select by an unknown":     step("        select: nope\n"),
		"run is a map":             "version: 1\ngates: {check: {steps: [{id: a, run: {x: 1}}]}}\n",
		"absolute dir":             step("        dir: /etc\n"),
		"dir outside":              step("        dir: ../x\n"),
		"id with a hash":           "version: 1\ngates: {check: {steps: [{id: 'a#01', run: x}]}}\n",
		"trust unknown key":        "version: 1\ngates: {check: {trust: {streak: 3}, steps: [{id: a, run: x}]}}\n",
		"budget unknown key":       "version: 1\nbudget: {cores: 2}\ngates: {check: {steps: [{id: a, run: x}]}}\n",
	}
	for name, yml := range cases {
		t.Run(name, func(t *testing.T) {
			if problems := conforms(t, root, yml); len(problems) == 0 {
				t.Errorf("the schema accepts it:\n%s", yml)
			}
			if name == "split by an unknown name" || name == "select by an unknown" {
				return
			}
			if _, err := Parse("vtc.yml", []byte(yml)); err == nil {
				t.Errorf("the loader accepts it:\n%s", yml)
			}
		})
	}
}
