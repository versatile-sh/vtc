package ci_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

const validSelection = `{"schema":"vtc.selection/1","task":"test","splitter":"gotest","head":"aaaa","base":"bbbbbbbbbbbbbbbb","all":false,` +
	`"units":[{"id":"m/a"},{"id":"m/b","tests":["TestSave","TestLoad"]}],"selector":{"name":"s","version":"1"},"proof":{"ref":"p","digest":"sha256:0"}}`

func TestParseSelectionReadsTheContract(t *testing.T) {
	f, err := ci.ParseSelection([]byte(validSelection))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Units) != 2 || f.Units[1].Tests[0] != "TestSave" || f.Selector.Name != "s" || f.Proof.Ref != "p" {
		t.Fatalf("parsed %+v", f)
	}
}

func TestParseSelectionRefuses(t *testing.T) {
	cases := map[string]struct{ doc, want string }{
		"a major version it does not read": {strings.Replace(validSelection, "selection/1", "selection/2", 1), "major version"},
		"another document":                 {strings.Replace(validSelection, "vtc.selection/1", "other/1", 1), "is not vtc.selection/1"},
		"an unknown field":                 {strings.Replace(validSelection, `"all":false`, `"all":false,"extra":1`, 1), "extra"},
		"a missing head":                   {strings.Replace(validSelection, `"head":"aaaa",`, "", 1), "head"},
		"an empty tests list":              {strings.Replace(validSelection, `["TestSave","TestLoad"]`, `[]`, 1), "empty tests list"},
		"a repeated test":                  {strings.Replace(validSelection, `"TestLoad"`, `"TestSave"`, 1), "repeated"},
		"units with all":                   {strings.Replace(validSelection, `"all":false`, `"all":true`, 1), "units must be empty"},
		"data after the document":          {validSelection + " {}", "after top-level value"},
		"not json":                         {"nope", "invalid"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ci.ParseSelection([]byte(c.doc))
			if !errors.Is(err, ci.ErrSelection) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestSelectionCheckRefusesAnotherTaskSplitterOrCommit(t *testing.T) {
	f, err := ci.ParseSelection([]byte(validSelection))
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]error{
		"task":     f.Check("lint", "gotest", "aaaa"),
		"splitter": f.Check("test", "jest", "aaaa"),
		"commit":   f.Check("test", "gotest", "cccc"),
		"no git":   f.Check("test", "gotest", ""),
	} {
		if !errors.Is(got, ci.ErrSelection) {
			t.Fatalf("%s: err = %v", name, got)
		}
	}
	if err := f.Check("test", "gotest", "aaaa"); err != nil {
		t.Fatal(err)
	}
}

func TestSelectionNarrowRefusesAnUndeclaredTestAndKeepsTheRest(t *testing.T) {
	f, err := ci.ParseSelection([]byte(validSelection))
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]ci.Declared{"m/a": {Tests: []string{"TestX"}}, "m/b": {Tests: []string{"TestLoad", "TestSave", "TestDrop"}}}
	out, force, left, err := f.Narrow(declared)
	if err != nil {
		t.Fatal(err)
	}
	if len(out["m/b"].Tests) != 2 || len(declared["m/b"].Tests) != 3 || len(force) != 1 || force[0] != "m/b" || len(left) != 1 || left[0] != "m/b TestDrop" {
		t.Fatalf("narrow = %v %v %v", out, force, left)
	}
	if _, _, _, err := f.Narrow(map[string]ci.Declared{"m/b": {Tests: []string{"TestLoad"}}}); !errors.Is(err, ci.ErrSelection) {
		t.Fatalf("err = %v", err)
	}
}

func TestSelectionLineNamesTheSelectorBaseAndProof(t *testing.T) {
	f, err := ci.ParseSelection([]byte(validSelection))
	if err != nil {
		t.Fatal(err)
	}
	b := f.Block(ci.SelectionDigest([]byte(validSelection)), []string{"m/a", "m/b", "m/c"}, []string{"m/a", "m/b"}, nil)
	if got, want := b.Line(), "narrowed: 2 of 3 units by s 1, base bbbbbbbbbbbb, proof p"; got != want {
		t.Fatalf("line = %q, want %q", got, want)
	}
}
