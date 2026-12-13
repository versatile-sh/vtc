package impact_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/gotest/impact"
)

func TestLearnSelectsCoveringTests(t *testing.T) {
	root := writeModule(t, sample)
	files := digests(t, root)
	log := &logbook{}
	runner := &recording{log: log, inner: goRun{env: toolEnv}}
	m, err := impact.Learn(t.Context(), runner, impact.LearnOptions{
		Root: root, Dir: root, Packages: []string{mod + "/a", mod + "/b", mod + "/c", mod + "/d", mod + "/bad"},
		Flags: []string{"-tags=impact"}, Env: toolEnv, Parallel: 4, Key: "key-1", Files: files,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !m.Valid(m.GoVersion, "key-1") || m.Valid("other", "key-1") || m.Valid(m.GoVersion, "other") || m.GoVersion == "" {
		t.Fatalf("valid %s %s", m.GoVersion, m.Key)
	}
	blob := strings.Join(log.snapshot(), "\n")
	for _, want := range []string{"-covermode=set", "-coverpkg=./...", "-tags=impact", "-test.list ^(Test|Fuzz|Example)"} {
		if !strings.Contains(blob, want) {
			t.Fatalf("commands missing %s\n%s", want, blob)
		}
	}
	for _, line := range log.snapshot() {
		if strings.Contains(line, "-test.run") && strings.Contains(line, "-tags") {
			t.Fatalf("test binary got build flags: %s", line)
		}
	}
	if outs := walkSuffix(t, root, ".out"); len(outs) > 0 {
		t.Fatalf("profiles left behind: %v", outs)
	}
	pkgs := []string{mod + "/a", mod + "/b", mod + "/c"}
	t.Run("function body", func(t *testing.T) {
		dir := copyTree(t, root)
		rewrite(t, dir, "a/a.go", "func Shared() int { return 1 }", "func Shared() int { return 11 }")
		got := m.Select(dir, []string{"a/a.go"}, []string{mod + "/a", mod + "/b"})
		exactly(t, got[mod+"/a"], "ExampleShared", "TestShared")
		exactly(t, got[mod+"/b"], "TestBShared")
	})
	t.Run("uncovered function", func(t *testing.T) {
		dir := copyTree(t, root)
		rewrite(t, dir, "a/a.go", "func Uncovered() int { return 3 }", "func Uncovered() int { return 30 }")
		got := m.Select(dir, []string{"a/a.go"}, []string{mod + "/a", mod + "/b"})
		allOf(t, got[mod+"/a"])
		allOf(t, got[mod+"/b"])
	})
	t.Run("init body", func(t *testing.T) {
		dir := copyTree(t, root)
		rewrite(t, dir, "a/a.go", "func init() { _ = 1 }", "func init() { _ = 2 }")
		got := m.Select(dir, []string{"a/a.go"}, pkgs)
		for _, pkg := range pkgs {
			allOf(t, got[pkg])
		}
	})
	t.Run("var const type import signature comment", func(t *testing.T) {
		edits := []struct{ old, new string }{
			{"var V = 1", "var V = 2"},
			{"const C = 1", "const C = 2"},
			{"type T struct{ N int }", "type T struct{ N int; M int }"},
			{"package a\n", "package a\n\nimport \"strings\"\n"},
			{"func OnlyA() int { return 2 }", "func OnlyA() string { return \"2\" }"},
			{"// package a is the sample.", "// package a changed."},
		}
		for _, edit := range edits {
			dir := copyTree(t, root)
			rewrite(t, dir, "a/a.go", edit.old, edit.new)
			got := m.Select(dir, []string{"a/a.go"}, pkgs)
			for _, pkg := range pkgs {
				allOf(t, got[pkg])
			}
		}
	})
	t.Run("new test", func(t *testing.T) {
		dir := copyTree(t, root)
		writeFile(t, filepath.Join(dir, "a", "z_test.go"), "package a\n\nimport \"testing\"\n\nfunc TestAdded(t *testing.T) {\n\tif Shared() != 1 {\n\t\tt.Fatal(\"added\")\n\t}\n}\n")
		got := m.Select(dir, []string{"a/z_test.go"}, []string{mod + "/a", mod + "/b"})
		exactly(t, got[mod+"/a"], "TestAdded")
		exactly(t, got[mod+"/b"])
	})
	t.Run("test body", func(t *testing.T) {
		dir := copyTree(t, root)
		rewrite(t, dir, "a/a_test.go", "t.Fatal(\"only\")", "t.Fatal(\"only-edited\")")
		got := m.Select(dir, []string{"a/a_test.go"}, []string{mod + "/a", mod + "/b"})
		exactly(t, got[mod+"/a"], "TestOnlyA")
		exactly(t, got[mod+"/b"])
	})
	t.Run("helper", func(t *testing.T) {
		dir := copyTree(t, root)
		rewrite(t, dir, "a/a_test.go", "func helper() int { return 4 }", "func helper() int { return 40 }")
		got := m.Select(dir, []string{"a/a_test.go"}, []string{mod + "/a", mod + "/b"})
		allOf(t, got[mod+"/a"])
		exactly(t, got[mod+"/b"])
	})
	t.Run("new test file with a helper", func(t *testing.T) {
		dir := copyTree(t, root)
		writeFile(t, filepath.Join(dir, "a", "h_test.go"), "package a\n\nimport \"testing\"\n\nfunc help() int { return 1 }\n\nfunc TestWithHelp(t *testing.T) {\n\tif help() != 1 {\n\t\tt.Fatal()\n\t}\n}\n")
		got := m.Select(dir, []string{"a/h_test.go"}, []string{mod + "/a", mod + "/b"})
		allOf(t, got[mod+"/a"])
		exactly(t, got[mod+"/b"])
	})
	t.Run("go mod and non go", func(t *testing.T) {
		dir := copyTree(t, root)
		for _, path := range []string{"go.mod", "README.md"} {
			got := m.Select(dir, []string{path}, pkgs)
			for _, pkg := range pkgs {
				allOf(t, got[pkg])
			}
		}
	})
	t.Run("deleted file", func(t *testing.T) {
		dir := copyTree(t, root)
		if err := os.Remove(filepath.Join(dir, "b", "b.go")); err != nil {
			t.Fatal(err)
		}
		got := m.Select(dir, []string{"b/b.go"}, pkgs)
		for _, pkg := range pkgs {
			allOf(t, got[pkg])
		}
	})
	t.Run("package with TestMain", func(t *testing.T) {
		dir := copyTree(t, root)
		rewrite(t, dir, "c/c.go", "func C() int { return 1 }", "func C() int { return 11 }")
		got := m.Select(dir, []string{"c/c.go"}, []string{mod + "/c"})
		exactly(t, got[mod+"/c"], "ExampleC", "TestC")
	})
	t.Run("os/exec package", func(t *testing.T) {
		dir := copyTree(t, root)
		rewrite(t, dir, "a/a.go", "func Shared() int { return 1 }", "func Shared() int { return 11 }")
		got := m.Select(dir, []string{"a/a.go"}, []string{mod + "/d", mod + "/a"})
		allOf(t, got[mod+"/d"])
		if !strings.Contains(got[mod+"/d"].Reason, "os/exec") {
			t.Fatalf("reason %s", got[mod+"/d"].Reason)
		}
		exactly(t, got[mod+"/a"], "ExampleShared", "TestShared")
		dir = copyTree(t, root)
		rewrite(t, dir, "d/d.go", "func D() int { return 1 }", "func D() int { return 11 }")
		got = m.Select(dir, []string{"d/d.go"}, []string{mod + "/d"})
		allOf(t, got[mod+"/d"])
	})
	t.Run("failing test", func(t *testing.T) {
		dir := copyTree(t, root)
		rewrite(t, dir, "a/a.go", "func Shared() int { return 1 }", "func Shared() int { return 11 }")
		got := m.Select(dir, []string{"a/a.go"}, []string{mod + "/bad", mod + "/a"})
		allOf(t, got[mod+"/bad"])
		if !strings.Contains(got[mod+"/bad"].Reason, "failed") {
			t.Fatalf("reason %s", got[mod+"/bad"].Reason)
		}
		exactly(t, got[mod+"/a"], "ExampleShared", "TestShared")
		dir = copyTree(t, root)
		rewrite(t, dir, "bad/bad.go", "func B() int { return 1 }", "func B() int { return 11 }")
		got = m.Select(dir, []string{"bad/bad.go"}, []string{mod + "/bad"})
		allOf(t, got[mod+"/bad"])
	})
	t.Run("save and load", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "impact.json")
		if err := m.Save(path); err != nil {
			t.Fatal(err)
		}
		loaded, ok, err := impact.Load(path)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		if !loaded.Valid(m.GoVersion, m.Key) || !maps.Equal(loaded.Files, m.Files) {
			t.Fatal("roundtrip identity")
		}
		dir := copyTree(t, root)
		rewrite(t, dir, "a/a.go", "func Shared() int { return 1 }", "func Shared() int { return 11 }")
		before := m.Select(dir, []string{"a/a.go"}, []string{mod + "/a", mod + "/b"})
		after := loaded.Select(dir, []string{"a/a.go"}, []string{mod + "/a", mod + "/b"})
		if !samePicks(before, after) {
			t.Fatalf("before %#v\nafter %#v", before, after)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("\n")) {
			t.Fatal("map is not compact")
		}
		var disk struct {
			Pkgs map[string]struct {
				Tests []string `json:"tests"`
				Sets  [][]int  `json:"sets"`
				Funcs map[string]struct {
					S int  `json:"s"`
					U bool `json:"u"`
				} `json:"funcs"`
			} `json:"pkgs"`
		}
		if err := json.Unmarshal(raw, &disk); err != nil {
			t.Fatal(err)
		}
		a := disk.Pkgs[mod+"/a"]
		nShared := 0
		for _, name := range a.Tests {
			if name == "TestShared" {
				nShared++
			}
		}
		if nShared != 1 {
			t.Fatalf("universe %v", a.Tests)
		}
		if a.Funcs["a/a.go#PairA"].S != a.Funcs["a/a.go#PairB"].S || a.Funcs["a/a.go#PairA"].U || a.Funcs["a/a.go#PairB"].U {
			t.Fatalf("pair sets %+v %+v", a.Funcs["a/a.go#PairA"], a.Funcs["a/a.go#PairB"])
		}
		shared := a.Funcs["a/a.go#Shared"].S
		if slices.Equal(a.Sets[a.Funcs["a/a.go#PairA"].S], a.Sets[shared]) {
			t.Fatal("pair and Shared collapsed into one set")
		}
		missing, ok, err := impact.Load(filepath.Join(t.TempDir(), "missing.json"))
		if err != nil || ok || missing.Valid(m.GoVersion, m.Key) {
			t.Fatalf("missing: ok=%v err=%v", ok, err)
		}
		if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := impact.Load(path); err == nil || ok {
			t.Fatal("corrupt file was accepted")
		}
	})
}

func TestUnstableCoverageIsAlways(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod":    "module example.com/u\n\ngo 1.24\n",
		"u.go":      "package u\n\nfunc Uncovered() int { return 3 }\n\nfunc SideA() int { return 1 }\n\nfunc SideB() int { return 2 }\n\nfunc Stable() int { return 4 }\n",
		"u_test.go": "package u\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestUnstable(t *testing.T) {\n\t_, err := os.ReadFile(\"mark\")\n\tif err != nil {\n\t\tif err := os.WriteFile(\"mark\", []byte(\"x\"), 0o600); err != nil {\n\t\t\tt.Fatal(err)\n\t\t}\n\t\tif SideA() != 1 {\n\t\t\tt.Fatal(\"a\")\n\t\t}\n\t\treturn\n\t}\n\tif SideB() != 2 {\n\t\tt.Fatal(\"b\")\n\t}\n}\n\nfunc TestStable(t *testing.T) {\n\tif Stable() != 4 {\n\t\tt.Fatal(\"stable\")\n\t}\n}\n",
	})
	m, err := impact.Learn(t.Context(), goRun{env: toolEnv}, impact.LearnOptions{
		Root: root, Dir: root, Packages: []string{"example.com/u"}, Env: toolEnv, Key: "twice",
		Files: digests(t, root), Twice: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := copyTree(t, root)
	rewrite(t, dir, "u.go", "func Uncovered() int { return 3 }", "func Uncovered() int { return 30 }")
	got := m.Select(dir, []string{"u.go"}, []string{"example.com/u"})
	allOf(t, got["example.com/u"])
	dir = copyTree(t, root)
	rewrite(t, dir, "u.go", "func SideA() int { return 1 }", "func SideA() int { return 10 }")
	got = m.Select(dir, []string{"u.go"}, []string{"example.com/u"})
	exactly(t, got["example.com/u"], "TestUnstable")
	dir = copyTree(t, root)
	rewrite(t, dir, "u.go", "func Stable() int { return 4 }", "func Stable() int { return 40 }")
	got = m.Select(dir, []string{"u.go"}, []string{"example.com/u"})
	exactly(t, got["example.com/u"], "TestStable", "TestUnstable")
}

func TestLearnRejectsANilRunner(t *testing.T) {
	if _, err := impact.Learn(context.Background(), nil, impact.LearnOptions{Dir: t.TempDir()}); err == nil {
		t.Fatal("nil runner was accepted")
	}
}

func TestBuildFailureIsOpaque(t *testing.T) {
	root := writeModule(t, map[string]string{
		"go.mod":    "module example.com/m\n\ngo 1.24\n",
		"p.go":      "package p\n\nfunc P() int { return 1 }\n",
		"p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestP(t *testing.T) {\n\tif P() != 1 {\n\t\tt.Fatal()\n\t}\n}\n",
	})
	runner := fakeRun{list: listJSON(t, root, "example.com/m", []string{"p.go"}, []string{"p_test.go"})}
	m, err := impact.Learn(t.Context(), runner, impact.LearnOptions{
		Root: root, Dir: root, Packages: []string{"example.com/m"}, Key: "build", Files: digests(t, root),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := m.Select(root, nil, []string{"example.com/m"})
	allOf(t, got["example.com/m"])
	if !strings.Contains(got["example.com/m"].Reason, "build failed") {
		t.Fatalf("reason %s", got["example.com/m"].Reason)
	}
}

const mod = "example.com/m"

var toolEnv = []string{"GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off"}

var sample = map[string]string{
	"go.mod":          "module example.com/m\n\ngo 1.24\n",
	"a/a.go":          "package a\n\n// package a is the sample.\n\nconst C = 1\n\nvar V = 1\n\ntype T struct{ N int }\n\nfunc init() { _ = 1 }\n\nfunc Shared() int { return 1 }\n\nfunc OnlyA() int { return 2 }\n\nfunc Uncovered() int { return 3 }\n\nfunc PairA() int { return 4 }\n\nfunc PairB() int { return 5 }\n\nfunc (t T) M() int { return t.N }\n",
	"a/a_test.go":     "package a\n\nimport (\n\t\"fmt\"\n\t\"testing\"\n)\n\nfunc helper() int { return 4 }\n\nfunc TestShared(t *testing.T) {\n\tif Shared() != 1 {\n\t\tt.Fatal(\"shared\")\n\t}\n}\n\nfunc TestOnlyA(t *testing.T) {\n\tif OnlyA() != 2 {\n\t\tt.Fatal(\"only\")\n\t}\n}\n\nfunc TestPair(t *testing.T) {\n\tif PairA()+PairB() != 9 {\n\t\tt.Fatal(\"pair\")\n\t}\n}\n\nfunc TestHelper(t *testing.T) {\n\tif helper() != 4 {\n\t\tt.Fatal(\"helper\")\n\t}\n}\n\nfunc ExampleShared() {\n\tfmt.Println(Shared())\n\t// Output:\n\t// 1\n}\n\nfunc FuzzOnlyA(f *testing.F) {\n\tf.Fuzz(func(t *testing.T, n byte) {\n\t\tif OnlyA() != 2 {\n\t\t\tt.Fatal(n)\n\t\t}\n\t})\n}\n",
	"b/b.go":          "package b\n\nfunc Local() int { return 1 }\n",
	"b/b_test.go":     "package b_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/a\"\n\t\"example.com/m/b\"\n)\n\nfunc TestBShared(t *testing.T) {\n\tif a.Shared() != 1 {\n\t\tt.Fatal(\"shared\")\n\t}\n\tif (a.T{N: 2}).M() != 2 {\n\t\tt.Fatal(\"method\")\n\t}\n}\n\nfunc TestBLocal(t *testing.T) {\n\tif b.Local() != 1 {\n\t\tt.Fatal(\"local\")\n\t}\n}\n",
	"c/c.go":          "package c\n\nfunc C() int { return 1 }\n\nfunc C2() int { return 2 }\n",
	"c/c_test.go":     "package c\n\nimport (\n\t\"fmt\"\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { os.Exit(m.Run()) }\n\nfunc TestC(t *testing.T) {\n\tif C() != 1 {\n\t\tt.Fatal(\"c\")\n\t}\n}\n\nfunc TestCOther(t *testing.T) {\n\tif C2() != 2 {\n\t\tt.Fatal(\"c2\")\n\t}\n}\n\nfunc ExampleC() {\n\tfmt.Println(C())\n\t// Output:\n\t// 1\n}\n",
	"d/d.go":          "package d\n\nfunc D() int { return 1 }\n",
	"d/d_test.go":     "package d\n\nimport (\n\t\"os/exec\"\n\t\"testing\"\n)\n\nfunc TestD(t *testing.T) {\n\tif _, err := exec.LookPath(\"go\"); err != nil {\n\t\tt.Fatal(err)\n\t}\n\tif D() != 1 {\n\t\tt.Fatal(\"d\")\n\t}\n}\n",
	"bad/bad.go":      "package bad\n\nfunc B() int { return 1 }\n",
	"bad/bad_test.go": "package bad\n\nimport \"testing\"\n\nfunc TestFails(t *testing.T) { t.Fatal(\"fail on purpose\") }\n",
}

type goRun struct{ env []string }

func (g goRun) WithEnv(env map[string]string) gotest.Runner {
	next := slices.Clone(g.env)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		next = append(next, k+"="+env[k])
	}
	return goRun{env: next}
}

func (g goRun) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	base := append(os.Environ(), g.env...)
	cmd.Env = base
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		text := strings.TrimSpace(stderr.String())
		if len(text) > 500 {
			text = text[len(text)-500:]
		}
		return out, fmt.Errorf("%w: %s", err, text)
	}
	return out, nil
}

type logbook struct {
	mu   sync.Mutex
	cmds []string
}

func (l *logbook) add(s string) {
	l.mu.Lock()
	l.cmds = append(l.cmds, s)
	l.mu.Unlock()
}

func (l *logbook) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.cmds)
}

type recording struct {
	inner gotest.Runner
	log   *logbook
}

func (r *recording) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	r.log.add(name + " " + strings.Join(args, " "))
	return r.inner.Run(ctx, dir, name, args...)
}

func (r *recording) WithEnv(env map[string]string) gotest.Runner {
	inner := r.inner
	if w, ok := inner.(interface {
		WithEnv(map[string]string) gotest.Runner
	}); ok {
		inner = w.WithEnv(env)
	}
	return &recording{inner: inner, log: r.log}
}

type fakeRun struct{ list []byte }

func (f fakeRun) Run(_ context.Context, _, name string, args ...string) ([]byte, error) {
	if name == "go" && len(args) > 0 && args[0] == "env" {
		return []byte("go1.27.3\n"), nil
	}
	if name == "go" && len(args) > 0 && args[0] == "list" {
		return f.list, nil
	}
	return nil, errors.New("build failed: deliberate")
}

func listJSON(t *testing.T, dir, path string, goFiles, testFiles []string) []byte {
	t.Helper()
	payload := map[string]any{
		"ImportPath":  path,
		"Dir":         dir,
		"GoFiles":     goFiles,
		"TestGoFiles": testFiles,
		"Module":      map[string]any{"Path": path, "Dir": dir, "Main": true},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		writeFile(t, filepath.Join(root, filepath.FromSlash(name)), body)
	}
	return root
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func digests(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func copyTree(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func rewrite(t *testing.T, root, rel, old, new string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(body, []byte(old)) != 1 {
		t.Fatalf("%s has %d of %q", rel, bytes.Count(body, []byte(old)), old)
	}
	if err := os.WriteFile(path, bytes.Replace(body, []byte(old), []byte(new), 1), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exactly(t *testing.T, got impact.Pick, tests ...string) {
	t.Helper()
	if got.All {
		t.Fatalf("All (%s), want %v", got.Reason, tests)
	}
	if tests == nil {
		tests = []string{}
	}
	if !slices.Equal(got.Tests, tests) {
		t.Fatalf("tests %v, want %v (%s)", got.Tests, tests, got.Reason)
	}
}

func allOf(t *testing.T, got impact.Pick) {
	t.Helper()
	if !got.All || got.Reason == "" {
		t.Fatalf("%+v", got)
	}
}

func samePicks(a, b map[string]impact.Pick) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || av.All != bv.All || av.Reason != bv.Reason || !slices.Equal(av.Tests, bv.Tests) {
			return false
		}
	}
	return true
}

func walkSuffix(t *testing.T, root, suffix string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, suffix) {
			out = append(out, path)
		}
		return nil
	})
	return out
}
