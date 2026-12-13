package gotest_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

type depsRunner struct {
	out  string
	err  error
	args []string
}

func (d *depsRunner) Run(_ context.Context, _, name string, args ...string) ([]byte, error) {
	d.args = append([]string{name}, args...)
	return []byte(d.out), d.err
}

func depsModule(t *testing.T) (string, *depsRunner) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"a", "b/testdata", "c", "d", "tool"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root, &depsRunner{out: strings.ReplaceAll(fixture(t, "deps.json"), "ROOT", filepath.ToSlash(root))}
}

func TestAffectedFollowsReverseDependenciesIncludingTests(t *testing.T) {
	cases := []struct {
		name    string
		changed []string
		want    []string
	}{
		{"a leaf reaches its importers", []string{"a/a.go"}, []string{"example.com/m/a", "example.com/m/b", "example.com/m/tool"}},
		{"an external test import reaches the tested package", []string{"c/c.go"}, []string{"example.com/m/b", "example.com/m/c"}},
		{"an embedded file reaches its package", []string{"b/data.txt"}, []string{"example.com/m/b", "example.com/m/tool"}},
		{"testdata reaches its package", []string{"b/testdata/x"}, []string{"example.com/m/b", "example.com/m/tool"}},
		{"a package with no importer reaches itself", []string{"d/d_test.go"}, []string{"example.com/m/d"}},
		{"a test file reaches its own package only", []string{"a/a_test.go"}, []string{"example.com/m/a"}},
		{"an external test file reaches its own package only", []string{"b/b_test.go"}, []string{"example.com/m/b"}},
		{"a deleted file maps by its folder", []string{"d/gone.go"}, []string{"example.com/m/d"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, r := depsModule(t)
			g, err := gotest.New(r)
			if err != nil {
				t.Fatal(err)
			}
			got := g.Affected(t.Context(), root, root, []string{"./..."}, c.changed, false)
			if got.All || !slices.Equal(got.Packages, c.want) {
				t.Fatalf("got %+v, want %v", got, c.want)
			}
			if !slices.Equal(r.args, []string{"go", "list", "-deps", "-test", gotest.AffectedJSON, "./..."}) {
				t.Fatalf("args %v", r.args)
			}
		})
	}
}

func TestAffectedWidensToAllWhenUnsure(t *testing.T) {
	cases := []struct {
		name    string
		changed []string
		err     error
		reason  string
	}{
		{"go.mod", []string{"go.mod"}, nil, "go.mod changed"},
		{"go.sum in a nested module", []string{"sub/go.sum"}, nil, "sub/go.sum changed"},
		{"go.work", []string{"go.work"}, nil, "go.work changed"},
		{"vendor", []string{"vendor/x/y.go"}, nil, "vendored"},
		{"outside the project", []string{"../other/x.go"}, nil, "outside the project"},
		{"a file in no package", []string{"docs/guide.md"}, nil, "docs/guide.md is in no package"},
		{"a listing error", []string{"a/a.go"}, errors.New("exit status 1: broken import"), "go list failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, r := depsModule(t)
			r.err = c.err
			g, _ := gotest.New(r)
			got := g.Affected(t.Context(), root, root, nil, c.changed, false)
			if !got.All || !strings.Contains(got.Reason, c.reason) {
				t.Fatalf("got %+v, want all because %q", got, c.reason)
			}
		})
	}
}

func TestAffectedNamesThePackagesItLeavesOut(t *testing.T) {
	root, r := depsModule(t)
	g, _ := gotest.New(r)
	got := g.Affected(t.Context(), root, root, []string{"./..."}, []string{"a/a.go"}, true)
	if !slices.Equal(got.Packages, []string{"example.com/m/a", "example.com/m/b", "example.com/m/tool"}) || !slices.Equal(got.Others, []string{"example.com/m/c", "example.com/m/d"}) {
		t.Fatalf("got %+v", got)
	}
}

func TestStrictAffectedMapsOnlyGoFilesOfAPackageFolder(t *testing.T) {
	cases := []struct {
		name    string
		changed string
		want    []string
	}{
		{"a Go file in the package folder", "c/c.go", []string{"example.com/m/b", "example.com/m/c"}},
		{"an assembly file, which another package may include", "c/c_amd64.s", nil},
		{"a test file", "a/a_test.go", []string{"example.com/m/a"}},
		{"a data file in the package folder, which another package's test may read", "c/notes.txt", nil},
		{"testdata, which another package's test may read", "b/testdata/deep/x", nil},
		{"an embedded file, which another package's test may read", "b/data.txt", nil},
		{"a Go file under testdata", "b/testdata/x.go", nil},
		{"a file in a folder under a package that is no package", "c/fixtures/x.json", nil},
		{"a Go file in a folder that is no package", "c/_skip/x.go", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, r := depsModule(t)
			g, _ := gotest.New(r)
			got := g.Affected(t.Context(), root, root, []string{"./..."}, []string{c.changed}, true)
			if c.want == nil {
				if !got.All || !strings.Contains(got.Reason, "a test of any package may read it") {
					t.Fatalf("got %+v, want all", got)
				}
				return
			}
			if got.All || !slices.Equal(got.Packages, c.want) {
				t.Fatalf("got %+v, want %v", got, c.want)
			}
		})
	}
}

func TestAffectedWithNoChangeReachesNothingWithoutListing(t *testing.T) {
	root, r := depsModule(t)
	g, _ := gotest.New(r)
	got := g.Affected(t.Context(), root, root, nil, nil, false)
	if got.All || len(got.Packages) != 0 || r.args != nil {
		t.Fatalf("got %+v, listed %v", got, r.args)
	}
}

func TestBuildFlagsReachGoList(t *testing.T) {
	root, r := depsModule(t)
	g, _ := gotest.New(gotest.WithBuildFlags(r, gotest.BuildFlags("-race -count=1 -tags integration -run X")))
	g.Affected(t.Context(), root, root, []string{"./..."}, []string{"a/a.go"}, false)
	if !slices.Equal(r.args, []string{"go", "list", "-race", "-tags", "integration", "-deps", "-test", gotest.AffectedJSON, "./..."}) {
		t.Fatalf("args %v", r.args)
	}
}

func TestCompileFlagsAddTheFlagsThatChangeTheTestBinarysCode(t *testing.T) {
	got := gotest.CompileFlags("-short -race -tags integration -ldflags -X=main.v=1 --gcflags=all=-N -asmflags=all=-I=x -trimpath -cover -covermode=atomic -coverpkg=./... -count=1")
	want := []string{"-race", "-tags", "integration", "-ldflags=-X=main.v=1", "-gcflags=all=-N", "-asmflags=all=-I=x", "-trimpath"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBinaryFlagsAreTheRunTimeFlagsAsTestFlags(t *testing.T) {
	got := gotest.BinaryFlags("-race -short -cpu 1,2 -test.count=3 --parallel=2 -timeout=0 -short=false -v -shuffle on -ldflags -X=a.short=1 -covermode=set")
	want := []string{"-test.short", "-test.cpu=1,2", "-test.count=3", "-test.parallel=2", "-test.timeout=0", "-test.short=false"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestGOFLAGSBinaryFlagsSplitsByGosQuotingRules(t *testing.T) {
	got, err := gotest.GOFLAGSBinaryFlags(`-mod=mod  '-ldflags=-s -w' -short "-timeout=5m" -count=2 -tags=x`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-test.short", "-test.timeout=5m", "-test.count=2"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := gotest.GOFLAGSBinaryFlags(`-short '-ldflags=-s`); err == nil {
		t.Fatal("an unterminated quote was accepted")
	}
}

func TestCompileFlagsKeepAQuotedValueWhole(t *testing.T) {
	got := gotest.CompileFlags(`-short -ldflags "-s -w" -count=1`)
	want := []string{"-ldflags=-s -w"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
