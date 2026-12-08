package yamlfile_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/config/yamlfile"
	"github.com/versatile-sh/shinsoku/port"
)

func TestParseRefusesTheKeysOfTheTaskRunner(t *testing.T) {
	const step = "      - id: build\n        run: make\n"
	cases := map[string]string{
		"ui":         "version: 1\nui: tui\ngates:\n  check:\n    steps:\n" + step,
		"cache":      "version: 1\ngates:\n  check:\n    cache: {agreements: 20}\n    steps:\n" + step,
		"tools":      "version: 1\ngates:\n  check:\n    tools: [\"node --version\"]\n    steps:\n" + step,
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
