package yamlfile_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/config/yamlfile"
	"github.com/versatile-sh/vtc/port"
)

const selection = `version: 1
gates:
  check:
    always: [go.work, "tools/**"]
    trust: {agreements: 30}
    steps:
      - id: docs
        run: make docs
        inputs: ["docs/**", "!docs/drafts/**"]
      - id: test
        run: go test ./...
        select: gotest
      - id: race
        run: go test -race ./...
        select: {by: gotest, flags: "-race", packages: ["./a/...", "./b/..."]}
`

func TestParseReadsTheSelectionKeys(t *testing.T) {
	cfg, err := yamlfile.Parse("shinsoku.yml", []byte(selection))
	if err != nil {
		t.Fatal(err)
	}
	g := cfg.Gates[0]
	if g.Trust != 30 || !slices.Equal(g.Always, []string{"go.work", "tools/**"}) {
		t.Fatalf("gate %+v", g)
	}
	if !slices.Equal(g.Steps[0].Inputs, []string{"docs/**", "!docs/drafts/**"}) || g.Steps[0].Select != nil {
		t.Fatalf("docs %+v", g.Steps[0])
	}
	if g.Steps[1].Select == nil || g.Steps[1].Select.By != "gotest" || len(g.Steps[1].Select.Options) != 0 {
		t.Fatalf("test %+v", g.Steps[1].Select)
	}
	if want := (&port.Select{By: "gotest", Options: map[string][]string{"flags": {"-race"}, "packages": {"./a/...", "./b/..."}}}); !reflect.DeepEqual(g.Steps[2].Select, want) {
		t.Fatalf("race %+v", g.Steps[2].Select)
	}
	out, err := yamlfile.Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	again, err := yamlfile.Parse("shinsoku.yml", out)
	if err != nil || !reflect.DeepEqual(again, cfg) {
		t.Fatalf("round trip: %v\n%s", err, out)
	}
}

func TestParseRefusesBrokenSelectionKeys(t *testing.T) {
	cases := map[string]string{
		"trust agreements 0":   strings.Replace(selection, "agreements: 30", "agreements: 0", 1),
		"unknown trust key":    strings.Replace(selection, "agreements: 30", "streak: 30", 1),
		"bad inputs glob":      strings.Replace(selection, `"docs/**"`, `"docs/[a"`, 1),
		"absolute inputs glob": strings.Replace(selection, `"docs/**"`, `"/docs/**"`, 1),
		"bad always glob":      strings.Replace(selection, `"tools/**"`, `"[x"`, 1),
		"select without by":    strings.Replace(selection, "select: gotest", "select: {flags: x}", 1),
	}
	for name, yml := range cases {
		if _, err := yamlfile.Parse("shinsoku.yml", []byte(yml)); err == nil || !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "fix:") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
