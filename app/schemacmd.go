package app

import (
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	jsonreport "github.com/versatile-sh/vtc/internal/report/json"
	"github.com/versatile-sh/vtc/internal/runrec"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/schema"
)

var schemaCommand = command{
	name: "schema", args: "[name]", example: "vtc schema check --json",
	summary: "Print the versioned shape of every JSON document vtc prints, or of the one named.",
	about: "Each document has a name and a version; a key is never renamed, removed or retyped within a version. A key marked ?\n" +
		"may be absent. Documents named here with a schema key carry \"schema\": \"<name>/<version>\" themselves.",
	options: []option{jsonOption},
}

type lsDoc struct {
	Gate  string     `json:"gate"`
	Tasks []taskJSON `json:"tasks"`
}

type shadowStatusDoc struct {
	Gate   string         `json:"gate"`
	Ledger string         `json:"ledger"`
	Steps  []standingJSON `json:"steps"`
	Trust  int            `json:"trust"`
}

type doctorDoc struct {
	Checks []doctorCheck `json:"checks"`
	OK     bool          `json:"ok"`
}

type historyDoc struct {
	History []historyEntry `json:"history"`
}

type flakyDoc struct {
	Flaky []flakyTest `json:"flaky"`
}

type timesDoc struct {
	Times         []timeRow         `json:"times"`
	FirstFailures []firstFailureRow `json:"first_failures"`
}

type document struct {
	name    string
	version int
	command string
	root    any
}

func documents() []document {
	reports := jsonreport.Documents()
	return []document{
		{"vtc.error", 1, "any command with --json, on an error: one line on stderr", errorDoc{}},
		{"vtc.report", schema.Version, "run --json, report --json", reports["run"]},
		{"vtc.plan", 1, "plan --json", reports["plan"]},
		{"vtc.compare", 1, "compare --json", reports["compare"]},
		{"vtc.ls", 1, "ls --json", lsDoc{}},
		{"vtc.check", 1, "check --json", checkDoc{}},
		{"vtc.config.check", 1, "config check --json; on a problem it is on stdout and exit 2 with the error line on stderr", configCheckDoc{}},
		{"vtc.verify", 1, "verify --json", verifyDoc{}},
		{"vtc.inputs", 1, "inputs --json", inputsDoc{}},
		{"vtc.shardplan", 1, "plan <task> --shards n --json", shardPlanDoc{}},
		{"vtc.ci.plan", ci.Schema, "the plan file plan <task> --shards n writes (default " + defaultPlanFile + ")", ci.Plan{}},
		{"vtc.ci.record", ci.Schema, "the " + ci.RecordFile + " test --shard i writes in its record folder", ci.Record{}},
		{"vtc.spec.plan", spec.PlanSchema, "the plan file spec plan <task> --shards n writes (default " + specPlanFile + "), and spec plan --json", spec.Plan{}},
		{"vtc.spec.record", spec.RecordSchema, "the " + specRecordFile + " spec test --shard i writes in its record folder", spec.Record{}},
		{spec.ProgressName, spec.ProgressVersion, "one line of the " + specProgress + " spec test --shard i appends to in its record folder while it runs", spec.ProgressLine{}},
		{"vtc.spec.results", spec.ResultsSchema, "the " + specResultsFile + " spec test --shard i writes in its record folder, and the results of a shard of a spec or cypress split", spec.Results{}},
		{runrec.Name, runrec.Version, "the " + runrec.File + " every run and test --shard writes under .vtc/runs/<run>/", runrec.Record{}},
		{"vtc.explain", 1, "explain <package|package.TestName> --json", explained{}},
		{"vtc.explain.task", 1, "explain <task> --json", explainedTask{}},
		{"vtc.explain.code", 1, "explain <code> --json", errorClass{}},
		{"vtc.explain.codes", 1, "explain --codes --json", codesDoc{}},
		{"vtc.shadow.status", 1, "shadow status --json", shadowStatusDoc{}},
		{"vtc.history", 1, "history --json", historyDoc{}},
		{"vtc.runs", 1, "runs --json", runsDoc{}},
		{"vtc.runs.trends", 1, "runs trends --json", trendsDoc{}},
		{"vtc.times", 1, "times --json", timesDoc{}},
		{"vtc.flaky", 1, "flaky --json", flakyDoc{}},
		{"vtc.doctor", 1, "doctor --json", doctorDoc{}},
		{"vtc.cache.status", 1, "cache status --json", cacheDoc{}},
		{"vtc.version", 1, "version --json", BuildInfo{}},
	}
}

type schemaField struct {
	Path     string `json:"path"`
	Type     string `json:"type"`
	Optional bool   `json:"optional,omitempty"`
}

type schemaDoc struct {
	Name    string        `json:"name"`
	Version int           `json:"version"`
	Command string        `json:"command"`
	Fields  []schemaField `json:"fields"`
}

type schemasDoc struct {
	Documents []schemaDoc `json:"documents"`
}

func schemaCmd(args []string, stdout io.Writer) error {
	c := schemaCommand
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	name, err := oneOptional(positional, "document")
	if err != nil {
		return err
	}
	var out []schemaDoc
	for _, d := range documents() {
		if name == "" || d.name == name || d.name == "vtc."+name {
			out = append(out, schemaDoc{Name: d.name, Version: d.version, Command: d.command, Fields: shapeOf(reflect.TypeOf(d.root))})
		}
	}
	if len(out) == 0 {
		return codedUsage(codeUnknownTarget, fmt.Sprintf("no JSON document %q (see vtc schema)", name))
	}
	if *asJSON {
		return printJSON(stdout, schemasDoc{Documents: out})
	}
	for _, d := range out {
		fmt.Fprintf(stdout, "%s/%d  %s\n", d.Name, d.Version, d.Command)
		for _, f := range d.Fields {
			mark := ""
			if f.Optional {
				mark = "?"
			}
			fmt.Fprintf(stdout, "  %s%s %s\n", f.Path, mark, f.Type)
		}
	}
	return nil
}

var (
	timeType      = reflect.TypeFor[time.Time]()
	marshalerType = reflect.TypeFor[json.Marshaler]()
	textType      = reflect.TypeFor[encoding.TextMarshaler]()
)

func shapeOf(t reflect.Type) []schemaField {
	var out []schemaField
	walkShape(t, "", false, map[reflect.Type]bool{}, &out)
	return out
}

func walkShape(t reflect.Type, path string, optional bool, seen map[reflect.Type]bool, out *[]schemaField) {
	for t.Kind() == reflect.Pointer {
		t, optional = t.Elem(), true
	}
	add := func(kind string) {
		*out = append(*out, schemaField{Path: fieldPath(path), Type: kind, Optional: optional})
	}
	switch {
	case t == timeType:
		add("time")
		return
	case t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType),
		t.Implements(textType) || reflect.PointerTo(t).Implements(textType):
		add("string")
		return
	}
	switch t.Kind() {
	case reflect.String:
		add("string")
	case reflect.Bool:
		add("bool")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		add("int")
	case reflect.Float32, reflect.Float64:
		add("number")
	case reflect.Interface:
		add("any")
	case reflect.Slice, reflect.Array:
		add("array")
		walkShape(t.Elem(), path+"[]", false, seen, out)
	case reflect.Map:
		add("object")
		walkShape(t.Elem(), path+".*", false, seen, out)
	case reflect.Struct:
		if seen[t] {
			add("object (recursive)")
			return
		}
		seen[t] = true
		defer delete(seen, t)
		if path != "" {
			add("object")
		}
		walkFields(t, path, seen, out)
	default:
		add(t.Kind().String())
	}
}

func walkFields(t reflect.Type, path string, seen map[reflect.Type]bool, out *[]schemaField) {
	for f := range t.Fields() {
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				walkFields(ft, path, seen, out)
				continue
			}
		}
		if name == "" {
			name = f.Name
		}
		walkShape(f.Type, path+"."+name, strings.Contains(","+opts+",", ",omitempty,") || strings.Contains(","+opts+",", ",omitzero,"), seen, out)
	}
}

func fieldPath(p string) string {
	if p == "" {
		return "."
	}
	return p
}
