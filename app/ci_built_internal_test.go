package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/splitter/gotest"
)

func TestTheCommandsOfAMachineStartWithTheCutPackagesAndEndWithTheWholeOnes(t *testing.T) {
	cut := func(pkg string) []ci.Invocation { return []ci.Invocation{{Packages: []string{pkg}, Run: "^TestA$"}} }
	whole := []ci.Invocation{{Packages: []string{"m/a", "m/b"}}}
	if got := launchOrder([][]ci.Invocation{whole, cut("m/c"), cut("m/d")}); !slices.Equal(got, []int{1, 2, 0}) {
		t.Fatalf("order %v, want the cut packages first", got)
	}
	if got := launchOrder([][]ci.Invocation{whole}); !slices.Equal(got, []int{0}) {
		t.Fatalf("order %v of one command", got)
	}
}

func TestOnlyAnEngineCommandTellsWhenItIsBuilt(t *testing.T) {
	engine := engineCommand("go test -json -count=1 m/a")
	told, ok := markBuilt(engine, "/r/built 0")
	if !ok || !strings.Contains(told, gotest.EngineWord+" "+ci.Quote(gotest.BuiltWord+"/r/built 0")+" -json") {
		t.Fatalf("%q (%v)", told, ok)
	}
	o, rest := engineWords([]string{gotest.BuiltWord + "/r/built 0", gotest.StateWord + "/s", "-json"})
	if o.built != "/r/built 0" || o.state != "/s" || !slices.Equal(rest, []string{"-json"}) {
		t.Fatalf("read %+v and %q", o, rest)
	}
	if _, ok := markBuilt("go test -json m/a", "/r/b"); ok {
		t.Fatal("a plain go test tells nothing, so nobody may wait for it")
	}
}

func TestTheNextCommandWaitsForTheMarkOrForTheEndOfTheOneBefore(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "built")
	for name, free := range map[string]func(over chan struct{}){
		"mark": func(chan struct{}) { engineOptions{built: mark}.builtMark()() },
		"end":  func(over chan struct{}) { close(over) },
	} {
		over, done := make(chan struct{}), make(chan struct{})
		go func() { awaitBuilt(mark, over); close(done) }()
		select {
		case <-done:
			t.Fatalf("%s: went on before anything was built", name)
		case <-time.After(50 * time.Millisecond):
		}
		free(over)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: still waiting", name)
		}
		if _, err := os.Stat(mark); err == nil {
			t.Fatalf("%s: the mark is left in the record folder", name)
		}
	}
}
