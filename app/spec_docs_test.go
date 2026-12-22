package app_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/config/yamlfile"
	"github.com/versatile-sh/vtc/internal/split/spec"
	specsplit "github.com/versatile-sh/vtc/internal/splitter/spec"
)

var (
	yamlBlock = regexp.MustCompile("(?s)```yaml\n(.*?)```")
	flowStep  = regexp.MustCompile(`\{id: .*\}\}`)
)

func TestTheFixForASpecThatRanTwiceIsAStepVtcAccepts(t *testing.T) {
	for unit, listed := range map[string]string{spec.UnitFile: "a.js", spec.UnitName: "shop.CartTest"} {
		given := map[string][]string{"unit": {unit}, "command": {"run {specs} {results}"}, "files": {"*.js"}}
		if unit == spec.UnitName {
			given["list"] = []string{"ls"}
			delete(given, "files")
		}
		o, err := spec.ParseOptions(spec.Name, nil, given)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		for _, browser := range []string{"chrome.xml", "firefox.xml"} {
			if err := os.WriteFile(filepath.Join(dir, browser), []byte(`<testsuite name="`+listed+`"><testcase classname="`+listed+`" name="t"/></testsuite>`), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		got, err := o.Collect(t.TempDir(), dir, t.TempDir(), []string{listed}, []string{listed})
		if err != nil || len(got.Problems) != 1 || !strings.Contains(got.Problems[0], listed+" (chrome.xml, firefox.xml) ran more than once in this shard (fix: ") {
			t.Fatalf("unit %s: %q, %v", unit, got.Problems, err)
		}
		cfg, err := yamlfile.Parse("vtc.yml", []byte("version: 1\ngates:\n  check:\n    steps:\n      - "+flowStep.FindString(got.Problems[0])+"\n"))
		if err != nil {
			t.Errorf("unit %s: %v in\n%s", unit, err, got.Problems[0])
			continue
		}
		if fixed, err := specsplit.Options(cfg.Gates[0].Steps[0]); err != nil || fixed.Unit != unit {
			t.Errorf("unit %s: the step of the fix has unit %q: %v", unit, fixed.Unit, err)
		}
	}
}

func TestTheSpecStepsOfTheDocsAreAccepted(t *testing.T) {
	for name, holds := range map[string]int{"README.md": 5, "docs/spec-runners.md": 7} {
		text, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, m := range yamlBlock.FindAllStringSubmatch(string(text), -1) {
			block := m[1]
			if !strings.Contains(block, "by: "+spec.Name) && !strings.Contains(block, "by: "+spec.Cypress) {
				continue
			}
			if strings.HasPrefix(block, "- id: ") {
				block = "version: 1\ngates:\n  check:\n    steps:\n      " + strings.ReplaceAll(block, "\n", "\n      ")
			}
			cfg, err := yamlfile.Parse("vtc.yml", []byte(block))
			if err != nil {
				t.Errorf("%s: %v in\n%s", name, err, block)
				continue
			}
			for _, step := range cfg.Gates[0].Steps {
				if step.Split == nil || (step.Split.By != spec.Name && step.Split.By != spec.Cypress) {
					continue
				}
				found++
				if _, err := specsplit.Options(step); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
		}
		if found < holds {
			t.Errorf("found %d steps split by spec or cypress in %s, want %d", found, name, holds)
		}
	}
}
