package yamlfile_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/config/yamlfile"
	"github.com/versatile-sh/shinsoku/port"
)

func TestParseRefusesTheKeysOfTheTaskRunner(t *testing.T) {
	const step = "      - id: build\n        run: make\n"
	cases := map[string]string{
		"ui":         "version: 1\nui: tui\ngates:\n  check:\n    steps:\n" + step,
		"outputs":    "version: 1\ngates:\n  check:\n    steps:\n" + step + "        outputs: [\"bin/**\"]\n",
		"step cache": "version: 1\ngates:\n  check:\n    steps:\n" + step + "        cache: false\n",
	}
	for name, yml := range cases {
		_, err := yamlfile.Parse("shinsoku.yml", []byte(yml))
		if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "belongs to the task runner (versatile-sh/shinsoku)") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestParseRefusesTheResultCacheSettingsOfAGate(t *testing.T) {
	const yml = "version: 1\ngates:\n  check:\n    cache: {agreements: 20}\n    steps:\n      - id: build\n        run: make\n"
	if _, err := yamlfile.Parse("shinsoku.yml", []byte(yml)); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "cache takes ignore-env") {
		t.Fatalf("%v", err)
	}
}

func TestTheAffectedAndInputsKeysSurviveARoundTrip(t *testing.T) {
	const yml = "version: 1\naffected: false\ngates:\n  check:\n    cache: {ignore-env: [CI_*]}\n    tools: [\"go version\"]\n    steps:\n      - id: test\n        run: go test ./...\n"
	cfg, err := yamlfile.Parse("shinsoku.yml", []byte(yml))
	if err != nil {
		t.Fatal(err)
	}
	g := cfg.Gates[0]
	if !cfg.NoAffected || !reflect.DeepEqual(g.IgnoreEnv, []string{"CI_*"}) || !reflect.DeepEqual(g.Tools, []string{"go version"}) {
		t.Fatalf("%+v", cfg)
	}
	data, err := yamlfile.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := yamlfile.Parse("shinsoku.yml", data)
	if err != nil || !reflect.DeepEqual(again, cfg) {
		t.Fatalf("round trip: %v\n%s", err, data)
	}
	on, err := yamlfile.Parse("shinsoku.yml", []byte("version: 1\naffected: true\ngates:\n  check:\n    steps:\n      - id: test\n        run: x\n"))
	if err != nil || on.NoAffected {
		t.Fatalf("affected: true: %v %+v", err, on)
	}
}

func TestTheBudgetKeySurvivesARoundTrip(t *testing.T) {
	const yml = "version: 1\nbudget: {cpus: 3.5, mem: 4G}\ngates:\n  check:\n    steps:\n      - id: test\n        run: x\n"
	cfg, err := yamlfile.Parse("shinsoku.yml", []byte(yml))
	if err != nil || cfg.Budget != (port.Budget{CPUs: "3.5", Mem: "4G"}) {
		t.Fatalf("%v %+v", err, cfg.Budget)
	}
	data, err := yamlfile.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := yamlfile.Parse("shinsoku.yml", data)
	if err != nil || !reflect.DeepEqual(again, cfg) {
		t.Fatalf("round trip: %v\n%s", err, data)
	}
	off, err := yamlfile.Parse("shinsoku.yml", []byte("version: 1\nbudget: {cpus: 0, mem: 0}\ngates:\n  check:\n    steps:\n      - id: test\n        run: x\n"))
	if err != nil || off.Budget != (port.Budget{CPUs: "0", Mem: "0"}) {
		t.Fatalf("budget 0: %v %+v", err, off.Budget)
	}
}

func TestABadBudgetIsRejectedAtLoad(t *testing.T) {
	for yml, want := range map[string]string{
		"budget: {cpus: -2}":   `budget: cpus "-2"`,
		"budget: {mem: lots}":  `budget: mem "lots"`,
		"budget: {disk: 1G}":   "budget takes cpus and mem",
		"budget: {cpus: many}": `budget: cpus "many"`,
	} {
		_, err := yamlfile.Parse("shinsoku.yml", []byte("version: 1\n"+yml+"\ngates:\n  check:\n    steps:\n      - id: test\n        run: x\n"))
		if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", yml, err, want)
		}
	}
}
