package gotest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func decodedFields(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			out = append(out, decodedFields(f.Type)...)
			continue
		}
		if !slices.Contains(out, f.Name) {
			out = append(out, f.Name)
		}
	}
	return out
}

func TestTheJSONFieldsGoListPrintsAreExactlyTheFieldsDecoded(t *testing.T) {
	cases := map[string]struct {
		flag string
		into reflect.Type
	}{
		"Affected": {AffectedJSON, reflect.TypeFor[listedPackage]()},
		"Closure":  {ClosureJSON, reflect.TypeFor[closurePackage]()},
	}
	for name, c := range cases {
		got := strings.Split(strings.TrimPrefix(c.flag, "-json="), ",")
		want := decodedFields(c.into)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, slices.Compact(want)) {
			t.Fatalf("%s asks go list for %v but decodes %v: a field decoded and not asked is always empty, and asking Stale or StaleReason makes go run its staleness build", name, got, want)
		}
		if slices.Contains(got, "Stale") || slices.Contains(got, "StaleReason") {
			t.Fatalf("%s asks for staleness, which builds every package before listing", name)
		}
	}
}

func closureOf(t *testing.T, dir, flag string) []closurePackage {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-test", flag, "./...")
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %s: %v", flag, err)
	}
	var pkgs []closurePackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p closurePackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return pkgs
		} else if err != nil {
			t.Fatal(err)
		}
		pkgs = append(pkgs, p)
	}
}

func TestTheNamedFieldsDecodeAsThePlainJSONListingDoes(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":         "module example.com/f\n\ngo 1.21\n",
		"a/a.go":         "package a\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar Data string\n",
		"a/data.txt":     "x\n",
		"a/a_test.go":    "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",
		"a/x_test.go":    "package a_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/f/b\"\n)\n\nfunc TestX(t *testing.T) { _ = b.B }\n",
		"b/b.go":         "package b\n\nimport \"example.com/f/a\"\n\nvar B = a.Data\n",
		"b/b_linux.go":   "package b\n",
		"b/b_windows.go": "package b\n",
		"b/s.s":          "",
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	plain, named := closureOf(t, dir, "-json"), closureOf(t, dir, ClosureJSON)
	if len(plain) == 0 || !reflect.DeepEqual(plain, named) {
		t.Fatalf("go list with %s decodes differently from a plain -json listing:\nplain %+v\nnamed %+v", ClosureJSON, plain, named)
	}
}
