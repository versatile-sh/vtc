package yamlfile_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/config/yamlfile"
	"github.com/versatile-sh/shinsoku/port"
)

const example = `version: 1
gates:
  check:
    steps:
      - id: tools
        run: go build -o .bin/ ./cmd/...
      - id: lint
        run: mise run lint
        needs: [tools]
        locks: [gocache]
        env: { FOO: bar }
        dir: sub/dir/
        timeout: 30m
      - id: test
        run: ["cmd one", "cmd two"]
  fast:
    steps:
      - id: vet
        run: go vet ./...
`

func TestParseReadsTheContract(t *testing.T) {
	cfg, err := yamlfile.Parse("shinsoku.yml", []byte(example))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Gates) != 2 || cfg.Gates[0].Name != "check" || cfg.Gates[1].Name != "fast" {
		t.Fatalf("gates %+v", cfg.Gates)
	}
	lint := cfg.Gates[0].Steps[1]
	if lint.Dir != "sub/dir" || lint.Timeout != 30*time.Minute || lint.Env["FOO"] != "bar" || !slices.Equal(lint.Needs, []string{"tools"}) || !slices.Equal(lint.Locks, []string{"gocache"}) {
		t.Fatalf("lint %+v", lint)
	}
	if got := cfg.Gates[0].Steps[2].Run; !slices.Equal(got, []string{"cmd one", "cmd two"}) {
		t.Fatalf("test run %v", got)
	}
	if got := cfg.Gates[0].Steps[0].Run; !slices.Equal(got, []string{"go build -o .bin/ ./cmd/..."}) {
		t.Fatalf("tools run %v", got)
	}
}

func TestParseRejectsWithFileStepAndFix(t *testing.T) {
	tests := []struct {
		name string
		yml  string
		want []string
	}{
		{"unknown step key", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        need: [b]\n", []string{"shinsoku.yml:", "line 7", `unknown key "need"`, "fix:", "needs"}},
		{"unknown top key", "version: 1\ngate: {}\n", []string{"shinsoku.yml:", `unknown key "gate"`}},
		{"wrong version", "version: 2\ngates: {}\n", []string{"version is 2", "fix: set version: 1"}},
		{"no gates", "version: 1\n", []string{"no gates"}},
		{"bad timeout", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        timeout: soon\n", []string{"timeout \"soon\""}},
		{"unknown need", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        needs: [b]\n", []string{"shinsoku.yml:", `gate "check", step "a"`, `needs "b"`, "fix:"}},
		{"duplicate", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n      - id: a\n        run: y\n", []string{`step "a" is defined twice`}},
		{"cycle", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        needs: [b]\n      - id: b\n        run: y\n        needs: [a]\n", []string{"cycle"}},
		{"run map", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: {x: 1}\n", []string{"run must be a command or a list"}},
		{"reserved hash", "version: 1\ngates:\n  check:\n    steps:\n      - id: a#01\n        run: x\n", []string{`step "a#01"`, "reserved for the shards"}},
		{"bad isolate", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        isolate: container\n", []string{`isolate "container"`, "fix: use isolate: worktree"}},
		{"split without size", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        split: {by: gotest}\n", []string{"exactly one of target and shards"}},
		{"split with both sizes", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        split: {by: gotest, target: 2m, shards: 3}\n", []string{"exactly one of target and shards"}},
		{"split without by", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        split: {shards: 3}\n", []string{"split without by"}},
		{"split bad target", "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        split: {by: gotest, target: soon}\n", []string{`split target "soon"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := yamlfile.Parse("shinsoku.yml", []byte(tt.yml))
			if err == nil {
				t.Fatal("accepted")
			}
			if !errors.Is(err, port.ErrInvalid) {
				t.Errorf("%v is not ErrInvalid", err)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

func TestEncodeRoundTrips(t *testing.T) {
	cfg, err := yamlfile.Parse("shinsoku.yml", []byte(example))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Gates[0].Steps[1].Env["MODE"] = "off"
	data, err := yamlfile.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	back, err := yamlfile.Parse("shinsoku.yml", data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if len(back.Gates) != len(cfg.Gates) {
		t.Fatalf("gates %d", len(back.Gates))
	}
	for gi, g := range cfg.Gates {
		for si, s := range g.Steps {
			b := back.Gates[gi].Steps[si]
			if b.ID != s.ID || !slices.Equal(b.Run, s.Run) || !slices.Equal(b.Needs, s.Needs) || !slices.Equal(b.Locks, s.Locks) || b.Dir != s.Dir || b.Timeout != s.Timeout || len(b.Env) != len(s.Env) {
				t.Errorf("step %s: %+v, want %+v", s.ID, b, s)
			}
		}
	}
	if !strings.Contains(string(data), `MODE: "off"`) {
		t.Errorf("env value not quoted:\n%s", data)
	}
}

const splitExample = `version: 1
gates:
  check:
    steps:
      - id: test
        run: go test -race -count=1 -timeout 75m ./...
        isolate: worktree
        split:
          by: gotest
          target: 2m
          packages: ["./..."]
          flags: "-race -count=1 -timeout 75m"
`

func TestParseReadsSplitAndIsolate(t *testing.T) {
	cfg, err := yamlfile.Parse("shinsoku.yml", []byte(splitExample))
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Gates[0].Steps[0]
	want := port.Split{By: "gotest", Target: 2 * time.Minute, Options: map[string][]string{"packages": {"./..."}, "flags": {"-race -count=1 -timeout 75m"}}}
	if s.Isolate != port.IsolateWorktree || s.Split == nil || !reflect.DeepEqual(*s.Split, want) {
		t.Fatalf("step %+v split %+v", s, s.Split)
	}
	data, err := yamlfile.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	back, err := yamlfile.Parse("shinsoku.yml", data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if !reflect.DeepEqual(back, cfg) {
		t.Fatalf("round trip:\n%+v\n%+v", back.Gates[0].Steps[0], s)
	}
}

func TestStarterIsValid(t *testing.T) {
	if _, err := yamlfile.Parse("shinsoku.yml", yamlfile.Starter()); err != nil {
		t.Fatal(err)
	}
}

func TestDuplicateSplitKeyIsRejected(t *testing.T) {
	_, err := yamlfile.Parse("shinsoku.yml", []byte("version: 1\ngates:\n  check:\n    steps:\n      - id: t\n        run: go test ./...\n        split: {by: gotest, shards: 2, shards: 3}\n"))
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "split has shards twice") {
		t.Fatalf("err %v", err)
	}
}

func TestGateEnvIsUnderEachStepEnv(t *testing.T) {
	cfg, err := yamlfile.Parse("shinsoku.yml", []byte("version: 1\ngates:\n  check:\n    env: {A: gate, B: gate}\n    steps:\n      - id: t\n        run: \"true\"\n        env: {B: step}\n      - id: u\n        run: \"true\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := cfg.Gates[0].Steps; s[0].Env["A"] != "gate" || s[0].Env["B"] != "step" || s[1].Env["B"] != "gate" {
		t.Fatalf("env %v %v", s[0].Env, s[1].Env)
	}
}

func TestProblemsSplitsEveryLoaderMessage(t *testing.T) {
	_, err := yamlfile.Parse("shinsoku.yml", []byte("version: 1\ngates:\n  check:\n    stepz: []\n    steps:\n      - id: a\n        run: x\n        need: [b]\n"))
	got := yamlfile.Problems("shinsoku.yml", err)
	if len(got) != 2 || got[0].Line != 4 || got[0].Key != "stepz" || got[1].Line != 8 || got[1].Key != "need" || got[1].Fix == "" || got[1].File != "shinsoku.yml" {
		t.Fatalf("%+v", got)
	}
	_, err = yamlfile.Parse("shinsoku.yml", []byte("version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n        needs: [b]\n"))
	got = yamlfile.Problems("shinsoku.yml", err)
	if len(got) != 1 || got[0].Line != 0 || got[0].Key != "gates.check.steps.a" || !strings.Contains(got[0].Fix, "use one of") {
		t.Fatalf("%+v", got)
	}
	if yamlfile.Problems("shinsoku.yml", nil) != nil {
		t.Fatal("a nil error has no problems")
	}
}

func TestFailureFirstKeyRoundTrips(t *testing.T) {
	const yml = "version: 1\nfailure-first: false\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n"
	cfg, err := yamlfile.Parse("shinsoku.yml", []byte(yml))
	if err != nil || !cfg.NoFailureFirst {
		t.Fatalf("%v %+v", err, cfg)
	}
	data, err := yamlfile.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := yamlfile.Parse("shinsoku.yml", data)
	if err != nil || !again.NoFailureFirst {
		t.Fatalf("round trip: %v\n%s", err, data)
	}
	on, err := yamlfile.Parse("shinsoku.yml", []byte("version: 1\nfailure-first: true\ngates:\n  check:\n    steps:\n      - id: a\n        run: x\n"))
	if err != nil || on.NoFailureFirst {
		t.Fatalf("failure-first: true: %v %+v", err, on)
	}
}
