package jsonfile_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/config/jsonfile"
	"github.com/versatile-sh/shinsoku/config/yamlfile"
	"github.com/versatile-sh/shinsoku/port"
)

const sameCheckJSON = `{
  "$schema": "https://example.com/shinsoku.schema.json",
  "globalDependencies": ["tools/**"],
  "globalEnv": {"CGO_ENABLED": "0", "LEVEL": "gate"},
  "trust": {"agreements": 5},
  "cache": {"agreements": 20, "store": "fs", "ignore-env": ["CI_*"]},
  "tools": ["node --version"],
  "tasks": {
    "vet": {"command": "go vet ./...", "inputs": ["**/*.go"]},
    "build": {"command": ["go build ./...", "go build -o bin/x ./cmd/x"], "locks": ["cache"], "env": {"LEVEL": "step"}},
    "test": {
      "command": "go test -race -count=1 ./...",
      "dependsOn": ["build", "vet"],
      "timeout": "30m",
      "outputs": ["coverage.out"],
      "cache": false,
      "select": "gotest",
      "split": {"by": "gotest", "target": "2m", "flags": "-race -count=1", "tests": true}
    },
    "docs": {"command": "make docs", "dir": "site/", "isolate": "worktree", "select": {"by": "gotest", "packages": ["./docs/..."]}}
  }
}
`

const sameCheckYML = `version: 1
gates:
  check:
    always: ["tools/**"]
    env: {CGO_ENABLED: "0", LEVEL: gate}
    trust: {agreements: 5}
    cache: {agreements: 20, store: fs, ignore-env: ["CI_*"]}
    tools: ["node --version"]
    steps:
      - id: vet
        run: go vet ./...
        inputs: ["**/*.go"]
      - id: build
        run: [go build ./..., go build -o bin/x ./cmd/x]
        locks: [cache]
        env: {LEVEL: step}
      - id: test
        run: go test -race -count=1 ./...
        needs: [build, vet]
        timeout: 30m
        outputs: [coverage.out]
        cache: false
        select: gotest
        split: {by: gotest, target: 2m, flags: "-race -count=1", tests: true}
      - id: docs
        run: make docs
        dir: site
        isolate: worktree
        select: {by: gotest, packages: ["./docs/..."]}
`

func TestTheSameCheckInBothFormatsIsTheSameConfig(t *testing.T) {
	fromJSON, err := jsonfile.Parse(jsonfile.Name, []byte(sameCheckJSON))
	if err != nil {
		t.Fatal(err)
	}
	fromYML, err := yamlfile.Parse(yamlfile.Name, []byte(sameCheckYML))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromJSON, fromYML) {
		t.Fatalf("json\n%+v\nyml\n%+v", fromJSON, fromYML)
	}
	g := fromJSON.Gates[0]
	if ids := []string{g.Steps[0].ID, g.Steps[1].ID, g.Steps[2].ID, g.Steps[3].ID}; !reflect.DeepEqual(ids, []string{"vet", "build", "test", "docs"}) {
		t.Fatalf("tasks keep file order: %v", ids)
	}
	if test := g.Steps[2]; !test.OutputsSet || !reflect.DeepEqual(test.Outputs, []string{"coverage.out"}) || !test.NoCache || g.Steps[0].NoCache || g.Steps[0].OutputsSet {
		t.Fatalf("outputs and cache: false carry their meaning: %+v", g.Steps)
	}
	if g.Cache == nil || g.Cache.Agreements != 20 || !reflect.DeepEqual(g.Tools, []string{"node --version"}) {
		t.Fatalf("the cache section and tools: %+v %v", g.Cache, g.Tools)
	}
	if g.Steps[1].Env["LEVEL"] != "step" || g.Steps[0].Env["LEVEL"] != "gate" || g.Steps[0].Env["CGO_ENABLED"] != "0" {
		t.Fatalf("globalEnv sits under each task env: %v %v", g.Steps[0].Env, g.Steps[1].Env)
	}
}

func TestEncodeRoundTrips(t *testing.T) {
	cfg, err := jsonfile.Parse(jsonfile.Name, []byte(sameCheckJSON))
	if err != nil {
		t.Fatal(err)
	}
	data, err := jsonfile.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := jsonfile.Parse(jsonfile.Name, data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if !reflect.DeepEqual(cfg, again) {
		t.Fatalf("round trip changed the config:\n%s", data)
	}
	if !strings.Contains(string(data), `"command": "go test -race -count=1 ./..."`) || strings.Contains(string(data), `>`) {
		t.Fatalf("encoded:\n%s", data)
	}
	yml, err := yamlfile.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	viaYML, err := yamlfile.Parse(yamlfile.Name, yml)
	if err != nil || !reflect.DeepEqual(cfg, viaYML) {
		t.Fatalf("json to yml changed the config: %v\n%s", err, yml)
	}
}

func TestStarterParses(t *testing.T) {
	cfg, err := jsonfile.Parse(jsonfile.Name, jsonfile.Starter())
	if err != nil || len(cfg.Gates[0].Steps) != 3 || cfg.Gates[0].Steps[2].Timeout != 30*time.Minute {
		t.Fatalf("%v %+v", err, cfg)
	}
}

func TestEncodeRefusesSeveralGates(t *testing.T) {
	g := port.Gate{Name: "a", Steps: []port.Step{{ID: "x", Run: []string{"true"}}}}
	if _, err := jsonfile.Encode(port.Config{Gates: []port.Gate{g, g}}); !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestParseRefusesWhatHasNoMeaningHere(t *testing.T) {
	cases := map[string]struct{ file, want string }{
		"workspace dependency":  {`{"tasks": {"b": {"command": "x"}, "t": {"command": "y", "dependsOn": ["^b"]}}}`, `"^" means the task in the workspace packages`},
		"package#task":          {`{"tasks": {"t": {"command": "y", "dependsOn": ["web#build"]}}}`, `"package#task" names a task of a workspace package`},
		"turbo env list":        {`{"tasks": {"t": {"command": "y", "env": ["API_URL"]}}}`, `task "t" env is a list of names, as in turbo.json`},
		"turbo globalEnv list":  {`{"globalEnv": ["CI"], "tasks": {"t": {"command": "y"}}}`, `globalEnv is a list of names`},
		"both envs":             {`{"globalEnv": {}, "env": {}, "tasks": {"t": {"command": "y"}}}`, "both globalEnv and env are set"},
		"unknown top key":       {`{"watch": "tui", "tasks": {"t": {"command": "y"}}}`, `unknown key "watch" in the file`},
		"unknown task key":      {`{"tasks": {"t": {"command": "y", "persistent": true}}}`, `unknown key "persistent" in task "t"`},
		"turbo default marker":  {`{"tasks": {"t": {"command": "y", "inputs": ["$TURBO_DEFAULT$"]}}}`, "$TURBO_ marker"},
		"no tasks":              {`{}`, "no tasks"},
		"no command":            {`{"tasks": {"t": {}}}`, "has nothing to run"},
		"bad trust":             {`{"trust": {"agreements": 0}, "tasks": {"t": {"command": "y"}}}`, "has trust agreements 0"},
		"trust shape":           {`{"trust": 3, "tasks": {"t": {"command": "y"}}}`, `trust must be {"agreements": N}`},
		"bad cache":             {`{"cache": {"agreements": 0}, "tasks": {"t": {"command": "y"}}}`, "cache has agreements 0"},
		"cache shape":           {`{"cache": {"agreements": 2, "ttl": 3}, "tasks": {"t": {"command": "y"}}}`, `cache must be {"agreements": N}`},
		"task cache type":       {`{"tasks": {"t": {"command": "y", "cache": "no"}}}`, `task "t" cache must be true or false`},
		"shard mark":            {`{"tasks": {"t#1": {"command": "y"}}}`, "has a '#' in its id"},
		"bad timeout":           {`{"tasks": {"t": {"command": "y", "timeout": "soon"}}}`, `task "t" timeout "soon" is not a duration`},
		"twice":                 {`{"tasks": {"t": {"command": "y"}, "t": {"command": "z"}}}`, `tasks has "t" twice`},
		"trailing content":      {`{"tasks": {"t": {"command": "y"}}} {}`, "content after its closing brace"},
		"unknown need":          {`{"tasks": {"t": {"command": "y", "dependsOn": ["nope"]}}}`, `needs "nope", which is not a step`},
		"command of wrong type": {`{"tasks": {"t": {"command": 3}}}`, `task "t" command must be a command or a list of commands`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := jsonfile.Parse(jsonfile.Name, []byte(c.file))
			if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), c.want) || !strings.HasPrefix(err.Error(), jsonfile.Name+": ") {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestTheUIKeyIsTheSameInBothFormats(t *testing.T) {
	fromJSON, err := jsonfile.Parse(jsonfile.Name, []byte(`{"ui": "tui", "tasks": {"test": {"command": "go test ./..."}}}`))
	if err != nil {
		t.Fatal(err)
	}
	fromYML, err := yamlfile.Parse(yamlfile.Name, []byte("version: 1\nui: tui\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n"))
	if err != nil {
		t.Fatal(err)
	}
	if fromJSON.UI != "tui" || !reflect.DeepEqual(fromJSON, fromYML) {
		t.Fatalf("json\n%+v\nyml\n%+v", fromJSON, fromYML)
	}
	data, err := jsonfile.Encode(fromYML)
	if err != nil {
		t.Fatal(err)
	}
	again, err := jsonfile.Parse(jsonfile.Name, data)
	if err != nil || !reflect.DeepEqual(again, fromJSON) {
		t.Fatalf("json round trip: %v\n%s", err, data)
	}
	yml, err := yamlfile.Encode(fromJSON)
	if err != nil {
		t.Fatal(err)
	}
	viaYML, err := yamlfile.Parse(yamlfile.Name, yml)
	if err != nil || !reflect.DeepEqual(viaYML, fromJSON) {
		t.Fatalf("yml round trip: %v\n%s", err, yml)
	}
}

func TestTheUIKeyRefusesOtherValuesInBothFormats(t *testing.T) {
	if _, err := jsonfile.Parse(jsonfile.Name, []byte(`{"ui": "web", "tasks": {"test": {"command": "x"}}}`)); err == nil || !strings.Contains(err.Error(), "stream or tui") {
		t.Fatalf("json: %v", err)
	}
	if _, err := yamlfile.Parse(yamlfile.Name, []byte("version: 1\nui: web\ngates:\n  check:\n    steps:\n      - id: test\n        run: x\n")); err == nil || !strings.Contains(err.Error(), "stream or tui") {
		t.Fatalf("yml: %v", err)
	}
}

func TestTheAffectedKeyIsTheSameInBothFormats(t *testing.T) {
	fromJSON, err := jsonfile.Parse(jsonfile.Name, []byte(`{"affected": false, "tasks": {"test": {"command": "go test ./..."}}}`))
	if err != nil {
		t.Fatal(err)
	}
	fromYML, err := yamlfile.Parse(yamlfile.Name, []byte("version: 1\naffected: false\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !fromJSON.NoAffected || !reflect.DeepEqual(fromJSON, fromYML) {
		t.Fatalf("json\n%+v\nyml\n%+v", fromJSON, fromYML)
	}
	data, err := jsonfile.Encode(fromYML)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := jsonfile.Parse(jsonfile.Name, data); err != nil || !reflect.DeepEqual(again, fromJSON) {
		t.Fatalf("json round trip: %v\n%s", err, data)
	}
	yml, err := yamlfile.Encode(fromJSON)
	if err != nil {
		t.Fatal(err)
	}
	if viaYML, err := yamlfile.Parse(yamlfile.Name, yml); err != nil || !reflect.DeepEqual(viaYML, fromJSON) {
		t.Fatalf("yml round trip: %v\n%s", err, yml)
	}
	on, err := yamlfile.Parse(yamlfile.Name, []byte("version: 1\naffected: true\ngates:\n  check:\n    steps:\n      - id: test\n        run: x\n"))
	if err != nil || on.NoAffected {
		t.Fatalf("affected: true: %v %+v", err, on)
	}
	if _, err := jsonfile.Parse(jsonfile.Name, []byte(`{"affected": "no", "tasks": {"test": {"command": "x"}}}`)); err == nil || !strings.Contains(err.Error(), "true or false") {
		t.Fatalf("json: %v", err)
	}
}
