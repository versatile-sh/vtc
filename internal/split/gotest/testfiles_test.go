package gotest_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

type testFilesRunner struct {
	root  string
	batch bool
	mu    sync.Mutex
	calls [][]string
}

func (r *testFilesRunner) Run(_ context.Context, _, name string, args ...string) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, args)
	r.mu.Unlock()
	switch {
	case name != "go" || len(args) < 2 || args[0] != "list":
		return nil, errors.New("exit status 1")
	case args[1] == "./...":
		return []byte("m/a\nm/b\nm/c\n"), nil
	case !strings.HasPrefix(args[1], "-json="):
		return nil, errors.New("exit status 1")
	case len(args) > 3 && !r.batch:
		return nil, errors.New("exit status 1")
	}
	var b strings.Builder
	for _, pkg := range args[2:] {
		fmt.Fprintf(&b, `{"ImportPath": %q, "Dir": %q, "TestGoFiles": ["x_test.go"]}`+"\n", pkg, filepath.Join(r.root, path.Base(pkg)))
	}
	return []byte(b.String()), nil
}

func (r *testFilesRunner) listings() (batched, single int) {
	for _, args := range r.calls {
		switch {
		case len(args) < 2 || !strings.HasPrefix(args[1], "-json="):
		case len(args) > 3:
			batched++
		default:
			single++
		}
	}
	return batched, single
}

func heavyPackages(t *testing.T) (string, gotest.Times) {
	t.Helper()
	root := t.TempDir()
	times := gotest.Times{Packages: map[string]time.Duration{"m/c": time.Second}, Tests: map[string]map[string]time.Duration{}}
	for _, p := range []string{"a", "b"} {
		var src strings.Builder
		src.WriteString("package " + p + "\n\nimport \"testing\"\n")
		times.Packages["m/"+p] = 10 * time.Second
		times.Tests["m/"+p] = map[string]time.Duration{}
		for i := range 4 {
			name := fmt.Sprintf("Test%s%d", strings.ToUpper(p), i)
			fmt.Fprintf(&src, "\nfunc %s(t *testing.T) {}\n", name)
			times.Tests["m/"+p][name] = 2500 * time.Millisecond
		}
		if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p, "x_test.go"), []byte(src.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, times
}

func TestPlanListsTheTestFilesOfEveryHeavyPackageWithOneGoList(t *testing.T) {
	root, times := heavyPackages(t)
	r := &testFilesRunner{root: root, batch: true}
	plan, err := newGo(t, r).Plan(t.Context(), gotest.Options{Dir: "/repo", Count: 4, Times: times, CutTests: true})
	if err != nil {
		t.Fatal(err)
	}
	if batched, single := r.listings(); batched != 1 || single != 0 {
		t.Fatalf("%d batched and %d single test-file listings, want 1 and 0: %q", batched, single, r.calls)
	}
	for _, args := range r.calls {
		if args[0] == "test" {
			t.Fatalf("tests listed by go test -list %q, want them parsed from the listed files; notes %q", args, plan.Notes)
		}
	}
}

func TestPlanListsEachHeavyPackageAloneWhenTheBatchFails(t *testing.T) {
	root, times := heavyPackages(t)
	batch := &testFilesRunner{root: root, batch: true}
	want, err := newGo(t, batch).Plan(t.Context(), gotest.Options{Dir: "/repo", Count: 4, Times: times, CutTests: true})
	if err != nil {
		t.Fatal(err)
	}
	alone := &testFilesRunner{root: root}
	got, err := newGo(t, alone).Plan(t.Context(), gotest.Options{Dir: "/repo", Count: 4, Times: times, CutTests: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, single := alone.listings(); single != 2 {
		t.Fatalf("%d single test-file listings after a failed batch, want 2: %q", single, alone.calls)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plans differ:\n%+v\n%+v", got, want)
	}
}
