package app_test

import (
	"encoding/json"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

var inputsModule = map[string]string{
	"go.mod":                "module example.com/in\n\ngo 1.21\n",
	"go.sum":                "",
	"shinsoku.yml":          "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, target: 200ms, flags: \"-count=1\"}\n      - id: docs\n        run: cat docs/*\n        inputs: [\"docs/**\"]\n      - id: bare\n        run: echo hi\n",
	"docs/readme.md":        "docs\n",
	"a/a.go":                "package a\n\nimport \"example.com/in/b\"\n\nfunc A() int { return b.B() + 1 }\n",
	"a/a_test.go":           "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 3 {\n\t\tt.Fatal(A())\n\t}\n}\n",
	"a/embed.go":            "package a\n\nimport \"embed\"\n\n//go:embed assets/*.txt\nvar Assets embed.FS\n",
	"a/assets/x.txt":        "x\n",
	"a/testdata/case.txt":   "case\n",
	"a/fixture.json":        "{}\n",
	"a/_fix/deep/f.txt":     "fixture\n",
	"b/b.go":                "package b\n\nfunc B() int { return 2 }\n",
	"b/tagged_never.go":     "//go:build never\n\npackage b\n",
	"c/c.go":                "package c\n\nfunc C() int { return 3 }\n",
	"c/c_test.go":           "package c\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {}\n",
	".shinsoku/runs/x.json": "{}\n",
}

const shardPlan = `{"schema":1,"task":"test","patterns":["./..."],"identity":{"commit":"%s","tree":"%s"},` +
	`"shards":[{"index":0,"units":["example.com/in/a"],"estimate_ms":10},{"index":1,"units":["example.com/in/c TestC"],"estimate_ms":5}]}`

func inputsEnv(t *testing.T, files map[string]string, extra ...string) app.Env {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	return newEnv(t, dir, append([]string{"GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off"}, extra...)...)
}

func inputsOK(t *testing.T, env app.Env, args ...string) string {
	t.Helper()
	r := cli(t, env, append([]string{"inputs"}, args...)...)
	if r.code != app.ExitOK {
		t.Fatalf("inputs %v: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
	}
	return r.stdout
}

func TestInputsListsEveryKindOfFileAGoTestReads(t *testing.T) {
	env := inputsEnv(t, inputsModule)
	lines := strings.Split(strings.TrimSpace(inputsOK(t, env, "test")), "\n")
	var files, vars []string
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, "$"); ok {
			vars = append(vars, v)
			continue
		}
		files = append(files, l)
	}
	for _, want := range []string{"a/a.go", "a/a_test.go", "b/b.go", "b/tagged_never.go", "a/assets/x.txt", "a/testdata/case.txt",
		"a/fixture.json", "a/_fix/deep/f.txt", "c/c.go", "go.mod", "go.sum", "shinsoku.yml"} {
		if !slices.Contains(files, want) {
			t.Errorf("%s is read by the step and missing from the inputs:\n%s", want, strings.Join(files, "\n"))
		}
	}
	for _, never := range []string{"docs/readme.md", ".shinsoku/runs/x.json"} {
		if slices.Contains(files, never) {
			t.Errorf("%s is not read by the step and is listed", never)
		}
	}
	if !slices.IsSorted(files) || slices.ContainsFunc(files, filepath.IsAbs) {
		t.Errorf("the files are not sorted and repo-relative:\n%s", strings.Join(files, "\n"))
	}
	for _, want := range []string{"GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED", "GOEXPERIMENT"} {
		if !slices.Contains(vars, want) {
			t.Errorf("$%s is missing from the variables %v", want, vars)
		}
	}
}

func TestInputsHashMovesOnEveryEditTheStepCanSee(t *testing.T) {
	edits := map[string]struct {
		files map[string]string
		env   []string
	}{
		"dependency go file":    {files: map[string]string{"b/b.go": "package b\n\nfunc B() int { return 1 + 1 }\n"}},
		"new go file in a dep":  {files: map[string]string{"b/more.go": "package b\n\nfunc More() {}\n"}},
		"build tag flipped":     {files: map[string]string{"b/tagged_never.go": "//go:build !never\n\npackage b\n"}},
		"embedded file":         {files: map[string]string{"a/assets/x.txt": "y\n"}},
		"new embedded file":     {files: map[string]string{"a/assets/z.txt": "z\n"}},
		"testdata file":         {files: map[string]string{"a/testdata/case.txt": "other\n"}},
		"new testdata file":     {files: map[string]string{"a/testdata/deep/new.txt": "new\n"}},
		"go.mod":                {files: map[string]string{"go.mod": "module example.com/in\n\ngo 1.22\n"}},
		"go.sum":                {files: map[string]string{"go.sum": "example.com/x v1.0.0 h1:x=\n"}},
		"configuration":         {files: map[string]string{"shinsoku.yml": strings.Replace(inputsModule["shinsoku.yml"], "200ms", "300ms", 1)}},
		"file beside a package": {files: map[string]string{"a/fixture.json": "{\"x\":1}\n"}},
		"underscore fixture":    {files: map[string]string{"a/_fix/deep/f.txt": "changed\n"}},
		"GOFLAGS":               {env: []string{"GOFLAGS=-tags=never"}},
		"GOARCH":                {env: []string{"GOARCH=" + otherArch()}},
		"CGO_CFLAGS":            {env: []string{"CGO_CFLAGS=-O3"}},
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			env := inputsEnv(t, inputsModule)
			before := inputsOK(t, env, "test", "--hash")
			writeFiles(t, env.Dir, edit.files)
			after := newEnv(t, env.Dir, append([]string{"GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off"}, edit.env...)...)
			after.Cache = env.Cache
			if got := inputsOK(t, after, "test", "--hash"); got == before {
				t.Fatalf("the hash did not move: %s", got)
			}
		})
	}
}

func TestInputsHashIgnoresWhatTheStepCannotRead(t *testing.T) {
	env := inputsEnv(t, inputsModule)
	before := inputsOK(t, env, "test", "--hash")
	writeFiles(t, env.Dir, map[string]string{"docs/readme.md": "other\n", ".shinsoku/runs/y.json": "{}\n"})
	if got := inputsOK(t, env, "test", "--hash"); got != before {
		t.Fatalf("an edit the step cannot read moved the hash: %s, then %s", before, got)
	}
}

func TestInputsHashIsStableAcrossRunsAndCheckouts(t *testing.T) {
	first := inputsEnv(t, inputsModule)
	h := inputsOK(t, first, "test", "--hash")
	if !strings.HasPrefix(h, "sha256-") || len(strings.TrimSpace(h)) != len("sha256-")+64 {
		t.Fatalf("not one sha256 digest: %q", h)
	}
	if again := inputsOK(t, first, "test", "--hash"); again != h {
		t.Fatalf("two runs on one tree: %s, then %s", h, again)
	}
	other := inputsEnv(t, inputsModule)
	if elsewhere := inputsOK(t, other, "test", "--hash"); elsewhere != h {
		t.Fatalf("the same tree in another folder: %s, then %s", h, elsewhere)
	}
	if list, otherList := inputsOK(t, first, "test"), inputsOK(t, other, "test"); list != otherList {
		t.Fatalf("the list depends on the folder:\n%s\n---\n%s", list, otherList)
	}
}

func TestInputsSeeANewlyImportedPackageAfterAWarmRun(t *testing.T) {
	env := inputsEnv(t, inputsModule)
	writeFiles(t, env.Dir, map[string]string{"plan.json": strings.ReplaceAll(shardPlan, "%s", "x")})
	before := inputsOK(t, env, "test", "--plan", "plan.json", "--shard", "0")
	if strings.Contains(before, "d/d.go") {
		t.Fatalf("d is not imported yet:\n%s", before)
	}
	writeFiles(t, env.Dir, map[string]string{
		"d/d.go": "package d\n\nfunc D() int { return 4 }\n",
		"b/b.go": "package b\n\nimport \"example.com/in/d\"\n\nfunc B() int { return d.D() - 2 }\n",
	})
	if after := inputsOK(t, env, "test", "--plan", "plan.json", "--shard", "0"); !strings.Contains(after, "d/d.go") {
		t.Fatalf("the warm listing missed the new import:\n%s", after)
	}
}

func TestInputsOfOneShardFollowOnlyItsUnits(t *testing.T) {
	files := maps.Clone(inputsModule)
	files["plan.json"] = strings.ReplaceAll(shardPlan, "%s", "one")
	env := inputsEnv(t, files)
	list := inputsOK(t, env, "--plan", "plan.json", "--shard", "0")
	if strings.Contains(list, "c/c.go") || !strings.Contains(list, "b/b.go") {
		t.Fatalf("shard 0 tests a, which reads b and not c:\n%s", list)
	}
	hash := func() string { return inputsOK(t, env, "test", "--plan", "plan.json", "--shard", "0", "--hash") }
	base := hash()
	writeFiles(t, env.Dir, map[string]string{"c/c.go": "package c\n\nfunc C() int { return 1 + 2 }\n"})
	writeFiles(t, env.Dir, map[string]string{"plan.json": strings.ReplaceAll(shardPlan, "%s", "two")})
	if got := hash(); got != base {
		t.Fatalf("an edit in another shard's package or a new commit in the plan moved shard 0: %s, then %s", base, got)
	}
	writeFiles(t, env.Dir, map[string]string{"plan.json": strings.Replace(strings.ReplaceAll(shardPlan, "%s", "two"), `"example.com/in/a"]`, `"example.com/in/a","example.com/in/c"]`, 1)})
	if got := hash(); got == base {
		t.Fatal("a shard given more units kept its hash")
	}
}

func TestInputsTurboGlobsCoverANewFileInAListedPackage(t *testing.T) {
	env := inputsEnv(t, inputsModule)
	var task struct {
		Inputs []string `json:"inputs"`
		Env    []string `json:"env"`
	}
	if err := json.Unmarshal([]byte(inputsOK(t, env, "test", "--format", "turbo")), &task); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(task.Env, "GOFLAGS") || !slices.Contains(task.Inputs, "$TURBO_ROOT$/go.mod") {
		t.Fatalf("turbo task: %+v", task)
	}
	for _, added := range []string{"b/new.go", "a/assets/new.txt", "a/testdata/x/y.txt", "a/_fix/other.txt", "c/c_extra_test.go"} {
		if !slices.ContainsFunc(task.Inputs, func(g string) bool { return globCovers(strings.TrimPrefix(g, "$TURBO_ROOT$/"), added) }) {
			t.Errorf("no glob of %v covers a new %s", task.Inputs, added)
		}
	}
	step := inputsOK(t, env, "test", "--format", "shinsoku")
	for _, want := range []string{"go:\n  packages:\n    - \"./...\"\n  flags: \"-count=1\"\n", "inputs:\n", "  - \"b/*\"\n", "  - \"a/testdata/**\"\n"} {
		if !strings.Contains(step, want) {
			t.Errorf("runner step lacks %q:\n%s", want, step)
		}
	}
}

func globCovers(glob, file string) bool {
	if root, ok := strings.CutSuffix(glob, "/**"); ok {
		return strings.HasPrefix(file, root+"/")
	}
	ok, err := path.Match(glob, file)
	return err == nil && ok
}

func TestInputsOfAStepWithInputsAndRefusals(t *testing.T) {
	env := inputsEnv(t, inputsModule)
	if got := inputsOK(t, env, "docs"); !strings.Contains(got, "docs/readme.md") || strings.Contains(got, "$GOFLAGS") || strings.Contains(got, "a/a.go") {
		t.Fatalf("a step with inputs lists them and no Go variable:\n%s", got)
	}
	for _, args := range [][]string{
		{"bare"},
		{"nope"},
		{},
		{"test", "--shard", "0"},
		{"test", "--hash", "--format", "turbo"},
		{"test", "--format", "yaml"},
	} {
		if r := cli(t, env, append([]string{"inputs"}, args...)...); r.code != app.ExitUsage {
			t.Errorf("inputs %v: exit %d, want %d\n%s", args, r.code, app.ExitUsage, r.stderr)
		}
	}
	for _, flag := range []string{"GOFLAGS=-overlay=overlay.json", "GOFLAGS=-modfile=alt.mod"} {
		swapped := newEnv(t, env.Dir, "GOTOOLCHAIN=local", "GOWORK=off", flag)
		if r := cli(t, swapped, "inputs", "test", "--hash"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "cannot be listed") {
			t.Errorf("%s: exit %d, want %d\n%s", flag, r.code, app.ExitUsage, r.stderr)
		}
	}
	overlaid := maps.Clone(inputsModule)
	overlaid["shinsoku.yml"] = strings.Replace(inputsModule["shinsoku.yml"], `flags: "-count=1"`, `flags: "-count=1 -overlay=o.json"`, 1)
	if r := cli(t, inputsEnv(t, overlaid), "inputs", "test"); r.code != app.ExitUsage {
		t.Errorf("-overlay in the step flags: exit %d, want %d\n%s", r.code, app.ExitUsage, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(env.Dir, ".shinsoku", "inputs")); err == nil {
		t.Error("the listing memo was written into the project")
	}
}

func TestInputsLeaveOutWhatGitIgnoresAndRunnerState(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	files := maps.Clone(inputsModule)
	files[".gitignore"] = "a/gen/\n"
	files["a/gen/out.txt"] = "generated\n"
	files["a/.turbo/turbo-test.log"] = "log\n"
	env := inputsEnv(t, files)
	git(t, env.Dir, "init", "-q", "-b", "main")
	before := inputsOK(t, env, "test", "--hash")
	if list := inputsOK(t, env, "test"); strings.Contains(list, "a/gen/out.txt") || strings.Contains(list, ".turbo") || !strings.Contains(list, "a/fixture.json") {
		t.Fatalf("ignored files and runner state are listed, or a kept file is not:\n%s", list)
	}
	writeFiles(t, env.Dir, map[string]string{"a/gen/out.txt": "again\n", "a/.turbo/turbo-test.log": "log 2\n"})
	if got := inputsOK(t, env, "test", "--hash"); got != before {
		t.Fatalf("an ignored file or runner log moved the hash: %s, then %s", before, got)
	}
}
