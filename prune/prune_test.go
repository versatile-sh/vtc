package prune_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/prune"
)

type goRunner struct{ env []string }

func (g goRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, g.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New(name + " " + strings.Join(args, " ") + ": " + err.Error() + ": " + stderr.String())
	}
	return out, nil
}

func offline(t *testing.T) goRunner {
	t.Helper()
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.Contains([]string{"GOWORK", "GOFLAGS", "GOPROXY", "GOTOOLCHAIN"}, k) {
			env = append(env, kv)
		}
	}
	return goRunner{env: append(env, "GOPROXY=off", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly")}
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func module(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":                       "module example.com/m\n\ngo 1.24\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ./third/lib\n",
		"third/lib/go.mod":             "module example.com/lib\n\ngo 1.24\n",
		"third/lib/lib.go":             "package lib\n\nfunc Name() string { return \"lib\" }\n",
		"third/lib/lib_test.go":        "package lib\n",
		"app/main.go":                  "package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/lib\"\n\t\"example.com/m/internal/a\"\n)\n\nfunc main() { fmt.Println(a.Data(), lib.Name()) }\n",
		"internal/a/a.go":              "package a\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\n// Data returns the embedded text.\nfunc Data() string { return data }\n",
		"internal/a/data.txt":          "embedded\n",
		"internal/a/a_test.go":         "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestData(t *testing.T) {\n\tb, err := os.ReadFile(\"testdata/want.txt\")\n\tif err != nil || string(b) != Data() {\n\t\tt.Fatal(err)\n\t}\n}\n",
		"internal/a/testdata/want.txt": "embedded\n",
		"internal/a/other_windows.go":  "package a\n",
		"unused/u.go":                  "package unused\n",
		"docs/notes.md":                "not needed\n",
		"config/app.yml":               "an input\n",
		"config/.env":                  "SECRET=ignored by git\n",
		"shinsoku.yml":                 "version: 1\n",
	})
	return root
}

func run(t *testing.T, r goRunner, dir string, args ...string) string {
	t.Helper()
	out, err := r.Run(t.Context(), dir, "go", args...)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func exists(t *testing.T, root, rel string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func TestPruneBuildTaskBuildsTheSameClosure(t *testing.T) {
	r := offline(t)
	root := module(t)
	out := filepath.Join(t.TempDir(), "out")
	res, err := prune.Prune(t.Context(), r, prune.Options{
		Root: root, Out: out, ConfigFiles: []string{"shinsoku.yml"}, Skip: []string{".git", ".shinsoku"},
		Tasks:  []prune.Task{{ID: "build", Packages: []string{"./app"}}},
		Inputs: func(rel string) bool { return strings.HasPrefix(rel, "config/") },
		Ignored: func(rels []string) ([]string, error) {
			return slices.DeleteFunc(slices.Clone(rels), func(r string) bool { return r != "config/.env" }), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"go.mod", "third/lib/go.mod", "third/lib/lib.go", "app/main.go", "internal/a/a.go",
		"internal/a/data.txt", "internal/a/other_windows.go", "shinsoku.yml", "config/app.yml"} {
		if !exists(t, out, rel) {
			t.Errorf("%s is missing from the pruned tree", rel)
		}
	}
	for _, rel := range []string{"config/.env", "unused/u.go", "docs/notes.md", "internal/a/a_test.go", "internal/a/testdata/want.txt", "third/lib/lib_test.go"} {
		if exists(t, out, rel) {
			t.Errorf("%s is in the pruned tree, but the build task does not need it", rel)
		}
	}
	if want := []string{"example.com/lib", "example.com/m/app", "example.com/m/internal/a"}; !slices.Equal(res.Packages, want) {
		t.Errorf("packages %v, want %v", res.Packages, want)
	}
	run(t, r, out, "build", "-o", os.DevNull, "./app")
	if got, want := run(t, r, out, "list", "-deps", "./app"), run(t, r, root, "list", "-deps", "./app"); got != want {
		t.Fatalf("go list -deps differs in the pruned tree:\n%s\nwant:\n%s", got, want)
	}
}

func TestPruneTestTaskCarriesTestData(t *testing.T) {
	r := offline(t)
	root := module(t)
	out := filepath.Join(t.TempDir(), "out")
	if _, err := prune.Prune(t.Context(), r, prune.Options{Root: root, Out: out,
		Tasks: []prune.Task{{ID: "test", Packages: []string{"./internal/..."}, Test: true}}}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"internal/a/a_test.go", "internal/a/testdata/want.txt"} {
		if !exists(t, out, rel) {
			t.Errorf("%s is missing from the pruned tree of a test task", rel)
		}
	}
	if exists(t, out, "app/main.go") {
		t.Error("app/main.go is in the pruned tree, but the test task does not reach it")
	}
	run(t, r, out, "test", "-count=1", "./internal/...")
	if got, want := run(t, r, out, "list", "-deps", "-test", "./internal/..."), run(t, r, root, "list", "-deps", "-test", "./internal/..."); got != want {
		t.Fatalf("go list -deps -test differs in the pruned tree:\n%s\nwant:\n%s", got, want)
	}
}

func TestPruneDockerSplitsDepsFromFull(t *testing.T) {
	r := offline(t)
	root := module(t)
	out := filepath.Join(t.TempDir(), "out")
	res, err := prune.Prune(t.Context(), r, prune.Options{Root: root, Out: out, Docker: true,
		Tasks: []prune.Task{{ID: "build", Packages: []string{"./app"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"go.mod", "third/lib/go.mod"}; !slices.Equal(res.Deps, want) {
		t.Fatalf("deps %v, want %v", res.Deps, want)
	}
	var deps []string
	err = filepath.WalkDir(filepath.Join(out, prune.DepsDir), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(filepath.Join(out, prune.DepsDir), p)
			deps = append(deps, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil || !slices.Equal(deps, res.Deps) {
		t.Fatalf("deps folder holds %v (%v), want %v", deps, err, res.Deps)
	}
	run(t, r, filepath.Join(out, prune.DepsDir), "mod", "download")
	run(t, r, filepath.Join(out, prune.FullDir), "build", "-o", os.DevNull, "./app")
}

func TestPruneWorkspaceKeepsEveryUsedModuleFile(t *testing.T) {
	r := offline(t)
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.work":          "go 1.24\n\nuse (\n\t./svc\n\t./shared\n\t./other\n)\n",
		"svc/go.mod":       "module example.com/svc\n\ngo 1.24\n",
		"svc/main.go":      "package main\n\nimport \"example.com/shared\"\n\nfunc main() { shared.Hello() }\n",
		"shared/go.mod":    "module example.com/shared\n\ngo 1.24\n",
		"shared/shared.go": "package shared\n\n// Hello does nothing.\nfunc Hello() {}\n",
		"other/go.mod":     "module example.com/other\n\ngo 1.24\n",
		"other/other.go":   "package other\n",
	})
	out := filepath.Join(t.TempDir(), "out")
	res, err := prune.Prune(t.Context(), r, prune.Options{Root: root, Out: out, Docker: true,
		Tasks: []prune.Task{{ID: "svc", Dir: "svc", Packages: []string{"./..."}}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"go.work", "other/go.mod", "shared/go.mod", "svc/go.mod"}; !slices.Equal(res.Deps, want) {
		t.Fatalf("deps %v, want %v", res.Deps, want)
	}
	full := filepath.Join(out, prune.FullDir)
	if exists(t, full, "other/other.go") {
		t.Error("other/other.go is in the pruned tree, but no task imports it")
	}
	run(t, r, filepath.Join(full, "svc"), "build", "-o", os.DevNull, ".")
	if got, want := run(t, r, filepath.Join(full, "svc"), "list", "-deps", "./..."), run(t, r, filepath.Join(root, "svc"), "list", "-deps", "./..."); got != want {
		t.Fatalf("go list -deps differs in the pruned workspace:\n%s\nwant:\n%s", got, want)
	}
}

func TestPruneRefusesANonEmptyOut(t *testing.T) {
	root := module(t)
	out := t.TempDir()
	writeTree(t, out, map[string]string{"keep.txt": "x"})
	_, err := prune.Prune(t.Context(), offline(t), prune.Options{Root: root, Out: out, Tasks: []prune.Task{{ID: "b", Packages: []string{"./app"}}}})
	if !errors.Is(err, prune.ErrInvalid) {
		t.Fatalf("err %v, want ErrInvalid for a non-empty out", err)
	}
}

func TestPruneRefusesAReplaceOutsideTheRoot(t *testing.T) {
	parent := t.TempDir()
	writeTree(t, parent, map[string]string{
		"lib/go.mod":   "module example.com/lib\n\ngo 1.24\n",
		"lib/lib.go":   "package lib\n",
		"repo/go.mod":  "module example.com/m\n\ngo 1.24\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ../lib\n",
		"repo/main.go": "package main\n\nimport _ \"example.com/lib\"\n\nfunc main() {}\n",
	})
	_, err := prune.Prune(t.Context(), offline(t), prune.Options{Root: filepath.Join(parent, "repo"), Out: filepath.Join(parent, "out"),
		Tasks: []prune.Task{{ID: "b", Packages: []string{"."}}}})
	if !errors.Is(err, prune.ErrInvalid) || !strings.Contains(err.Error(), "outside the root") {
		t.Fatalf("err %v, want ErrInvalid naming a module outside the root", err)
	}
}
