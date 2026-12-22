package yamlfile

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/port"
)

// SchemaURL is where the published schema is served; init writes it into the starter file.
const SchemaURL = "https://raw.githubusercontent.com/versatile-sh/vtc/main/docs/vtc.schema.json"

// Names lists the registered splitters and selectors the schema offers as values of by.
type Names struct{ Splitters, Selectors []string }

var (
	commandsType = reflect.TypeFor[commands]()
	durationType = reflect.TypeFor[duration]()
	selectType   = reflect.TypeFor[selectDef]()
	splitType    = reflect.TypeFor[splitDef]()
	runnerType   = reflect.TypeFor[runnerKey]()
)

const durationPattern = `^(0|([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+)$`

var scalarTypes = []string{"string", "number", "boolean"}

var descriptions = map[string]string{
	"file":                "vtc.yml: the gates of a project, read by vtc.",
	"file.version":        "The format version. Always 1.",
	"file.affected":       "false makes every run take every package of its go test steps, as --all does.",
	"file.failure-first":  "false keeps plan order: by default a run starts first the ready steps and shards that failed in recent runs, and spec plan puts first in each shard the specs that failed or were flaky in their last one.",
	"file.budget":         "Replaces the machine's CPUs and available memory as the run budget. --cpus and --mem win over it.",
	"file.gates":          "Named gates. Each has steps; a gate named check is the default.",
	"budgetDef":           "The run budget.",
	"budgetDef.cpus":      "CPU budget in cores; 0 turns the limit off.",
	"budgetDef.mem":       "Memory budget such as 512M or 2G; 0 turns the limit off.",
	"gateDef":             "One gate: a list of steps and the options that apply to all of them.",
	"gateDef.env":         "Variables given to every step; a step's own env wins.",
	"gateDef.steps":       "The steps, run in file order when serial, in waves by needs otherwise.",
	"gateDef.always":      "Globs of files that reach every step when they change under --affected.",
	"gateDef.trust":       "How much agreement a selection needs before it narrows a real run.",
	"gateDef.cache":       "Options of the inputs digest.",
	"gateDef.tools":       "Commands whose output joins the inputs digest, for example a tool version.",
	"trustDef":            "Trust of the selection.",
	"trustDef.agreements": "Agreements in a row between the selection and the full run before --affected narrows a step.",
	"cacheDef":            "Options of the inputs digest.",
	"cacheDef.ignore-env": "Variable names left out of the inputs digest.",
	"stepDef":             "One step of a gate.",
	"stepDef.id":          "Unique in the gate: letters, digits, '.', '_', ':' and '-'. Names the log file.",
	"stepDef.run":         "One shell command, or a list run in order that stops at the first failure. Each runs with sh -c.",
	"stepDef.needs":       "Ids of the steps that must pass first. A step whose need failed or was skipped is skipped.",
	"stepDef.locks":       "Named exclusive resources: two steps sharing a lock never run at the same time.",
	"stepDef.env":         "Variables added to the inherited environment, over the gate's env.",
	"stepDef.dir":         "Working directory, relative to the project root.",
	"stepDef.timeout":     "A Go duration such as 90s or 30m. At the timeout the step's process group is killed.",
	"stepDef.isolate":     "worktree runs the step in a fresh detached git worktree of HEAD.",
	"stepDef.inputs":      "Globs of the files that can change the step's result, relative to the project root; a leading ! excludes.",
	"stepDef.select":      "A selector that maps changed files to the step's units: a name, or a mapping with by and its options.",
	"stepDef.split":       "Shards the step: by names the splitter, then exactly one of target or shards, then the splitter's options.",
	"select.by":           "The selector.",
	"split.by":            "The splitter.",
	"split.target":        "A duration each shard should take, such as 2m.",
	"split.shards":        "A fixed number of shards.",
	"split.packages":      "gotest: the package patterns to list, default ./...",
	"split.flags":         "gotest: the go test flags every shard runs with.",
	"split.command":       "gotest: the command template, with {flags} and {packages}. spec: the command of one shard, with {specs} where its specs go, quoted by vtc, and {results} for the empty folder it writes its JUnit files to.",
	"split.tests":         "gotest: true lets a package over the target be cut by top-level test.",
	"split.subtests":      "gotest: false keeps a test whole although its subtests are known; with tests: true a dominant test is cut by its first-level subtests.",
	"split.nocut":         "gotest: patterns of tests never cut by subtest, each a test name or \"<package> <Test>\" with path.Match wildcards; use it for a test that asserts over all its subtests after they ran.",
	"split.binaries":      "gotest: reuse, link or build; reuse keeps each test binary and links it again only when its build changes; build makes plan --shards build every test binary once, as plan --build does.",
	"split.min":           "gotest: a duration under which the step runs unsplit; 0s always splits by target.",
	"split.overhead":      "gotest: a duration charged to every package in a shard for its test binary. spec and cypress: what one shard costs to start; default: learned from recorded runs.",
	"split.timeout-scope": "gotest: process says -timeout bounds each process of a package cut by test, as a lane that cuts by test and gives each process the same -timeout does; needs tests: true.",
	"split.local":         "gotest: shards keeps the shards on one machine instead of one go test.",
	"split.debug":         "gotest, vtc run: true links the test binaries of the vxtest engine with debug information, which they are built without by default; VTC_DEBUG=1 does the same.",
	"split.overlap":       "gotest, vtc run: true lets packages whose recorded run mostly waited run beside the -p ones; a package that fails there runs again without them and, when it passes, is reported as flaky.",
	"split.modules":       "gotest, plan --shards: the Go module directories, under the step's directory, that one plan lists and balances together; each runs its packages in its own directory.",
	"split.package-flags": "gotest, plan --shards: entries of the form import-path=go-test-words, or import-path/...=words, added after the step's flags for the matching packages, which run in a go test command of their own.",
	"split.package-env":   "gotest, plan --shards: entries of the form import-path=NAME=value, or import-path/...=NAME=value, set for the matching packages, which run in a go test command of their own.",
	"split.args":          "playwright: the words after npx playwright test in run; cypress: the words after npx cypress run in run.",
	"split.files":         "spec and cypress: globs of the spec files, relative to the step's directory, with *, ?, **, [ab], {a,b} and @(a|b); a leading ! excludes and the last match wins. cypress defaults to cypress/e2e/**/*.cy.{js,jsx,ts,tsx}.",
	"split.unit":          "spec: what one spec is: file, the default, or name for a runner that selects by class, package or test binary, with the names from list.",
	"split.list":          "spec: instead of files, a command that prints one spec per line: the path of a file or, with unit: name, a name.",
	"split.each":          "spec: how one spec is written in the command, with {} once where it goes, such as --tests {}; default {}.",
	"split.join":          "spec: space, the default, gives the command separate words for each spec; comma, or any other text such as \" | \", gives it one word with every spec and that text between them.",
	"split.default":       "spec and cypress: the time of a spec with no recorded time and no size, as every name has none; playwright: the time of an unknown test.",
	"split.process":       "spec: shard runs command once with every spec of the shard, spec once for each of them, so vtc sees each one start and end.",
	"split.max-failures":  "cypress, and spec with process: spec: a shard starts no other spec once this many of its specs failed; spec check then fails and names those that were not run.",
	"split.max-failed":    "spec and cypress: spec check passes with up to this many failed tests over all shards and fails above it; without it any failed test fails the check.",
	"split.max-flaky":     "spec and cypress: spec check fails above this many flaky tests, those that passed only on a retry, over all shards; without it none fails the check.",
}

var overrides = map[string]map[string]any{
	"file.version":    {"enum": []any{Version}},
	"budgetDef.cpus":  {"type": []any{"string", "number"}},
	"budgetDef.mem":   {"type": []any{"string", "number"}},
	"stepDef.id":      {"pattern": `^[A-Za-z0-9][A-Za-z0-9:._-]*$`},
	"stepDef.isolate": {"enum": []any{port.IsolateWorktree}},
	"stepDef.dir":     {"not": map[string]any{"anyOf": []any{map[string]any{"pattern": `^/`}, map[string]any{"pattern": `(^|/)\.\.(/|$)`}}}},
}

var splitOptions = []string{"packages", "flags", "command", "tests", "subtests", "nocut", "binaries", "min", "overhead", "timeout-scope", "local", "overlap", "debug", "modules", "package-flags", "package-env", "args", "unit", "files", "list", "each", "join", "process", "default", "max-failures", "max-failed", "max-flaky"}

type builder struct{ names Names }

// Schema renders the JSON Schema (draft-07) of vtc.yml from the types the loader decodes into.
func Schema(n Names) ([]byte, error) {
	b := builder{names: n}
	root := b.structNode(reflect.TypeFor[file]())
	root["$schema"] = "http://json-schema.org/draft-07/schema#"
	root["$id"] = SchemaURL
	root["title"] = "vtc.yml"
	root["required"] = []any{"version", "gates"}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (b builder) structNode(t reflect.Type) map[string]any {
	kind := t.Name()
	props := map[string]any{}
	for _, f := range reflect.VisibleFields(t) {
		key := yamlKey(f)
		if key == "" || isRunnerKey(f.Type) {
			continue
		}
		n := b.node(f.Type)
		if o, ok := overrides[kind+"."+key]; ok {
			if _, retype := o["type"]; retype {
				delete(n, "type")
			}
			maps.Copy(n, o)
		}
		if d, ok := descriptions[kind+"."+key]; ok {
			n["description"] = d
		}
		props[key] = n
	}
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if d, ok := descriptions[kind]; ok {
		out["description"] = d
	}
	return out
}

func (b builder) node(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t {
	case commandsType:
		return map[string]any{"oneOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}}
	case durationType:
		return map[string]any{"type": "string", "pattern": durationPattern}
	case selectType:
		return b.selectNode()
	case splitType:
		return b.splitNode()
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int:
		return map[string]any{"type": "integer"}
	case reflect.Slice:
		return map[string]any{"type": "array", "items": b.node(t.Elem())}
	case reflect.Map:
		if t.Elem().Kind() == reflect.String {
			return map[string]any{"type": "object", "additionalProperties": map[string]any{"type": scalarAny()}}
		}
		return map[string]any{"type": "object", "additionalProperties": b.node(t.Elem())}
	case reflect.Struct:
		return b.structNode(t)
	}
	panic("yamlfile: no schema for " + t.String())
}

func scalarAny() []any {
	out := make([]any, len(scalarTypes))
	for i, s := range scalarTypes {
		out[i] = s
	}
	return out
}

func optionValue() map[string]any {
	return map[string]any{"type": append(scalarAny(), "array"), "items": map[string]any{"type": scalarAny()}}
}

func byNode(values []string, desc string) map[string]any {
	n := map[string]any{"type": "string", "description": desc}
	if len(values) > 0 {
		n["enum"] = toAny(slices.Sorted(slices.Values(values)))
	}
	return n
}

func toAny(vs []string) []any {
	out := make([]any, len(vs))
	for i, v := range vs {
		out[i] = v
	}
	return out
}

func (b builder) selectNode() map[string]any {
	by := byNode(b.names.Selectors, descriptions["select.by"])
	return map[string]any{"oneOf": []any{
		byNode(b.names.Selectors, descriptions["stepDef.select"]),
		map[string]any{"type": "object", "required": []any{"by"}, "properties": map[string]any{"by": by}, "additionalProperties": optionValue()},
	}}
}

func (b builder) splitNode() map[string]any {
	props := map[string]any{
		"by":     byNode(b.names.Splitters, descriptions["split.by"]),
		"target": map[string]any{"type": "string", "pattern": durationPattern, "description": descriptions["split.target"]},
		"shards": map[string]any{"type": "integer", "minimum": 1, "description": descriptions["split.shards"]},
	}
	for _, k := range splitOptions {
		n := optionValue()
		n["description"] = descriptions["split."+k]
		props[k] = n
	}
	return map[string]any{
		"type": "object", "required": []any{"by"}, "properties": props, "additionalProperties": optionValue(),
		"oneOf": []any{map[string]any{"required": []any{"target"}}, map[string]any{"required": []any{"shards"}}},
	}
}

func yamlKey(f reflect.StructField) string {
	if !f.IsExported() {
		return ""
	}
	name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
	if name == "-" {
		return ""
	}
	return name
}

func isRunnerKey(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t == runnerType
}
