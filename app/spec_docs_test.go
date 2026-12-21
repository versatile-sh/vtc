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

var yamlBlock = regexp.MustCompile("(?s)```yaml\n(.*?)```")

func TestTheSpecStepsOfTheDocsAreAccepted(t *testing.T) {
	for name, holds := range map[string]int{"README.md": 3, "docs/spec-runners.md": 7} {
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
