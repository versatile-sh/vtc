package app

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

type overlapExec struct {
	mu      sync.Mutex
	running map[string]int
	most    int
	twice   bool
	beside  []bool
	all     chan struct{}
	want    int
}

func (e *overlapExec) Execute(_ context.Context, inv port.Invocation) port.Outcome {
	words := strings.Fields(strings.TrimSuffix(inv.Step.Run[0], ` > "$VTC_RESULTS"`))
	pkg := words[len(words)-1]
	for _, w := range words {
		if mark, ok := strings.CutPrefix(strings.Trim(w, "'"), gotest.BuiltWord); ok && os.WriteFile(mark, nil, 0o600) != nil {
			return port.Outcome{Status: schema.StatusFailed, ExitCode: 1}
		}
	}
	e.mu.Lock()
	e.running[pkg]++
	n := 0
	for _, c := range e.running {
		n += c
	}
	e.most, e.twice, e.beside = max(e.most, n), e.twice || e.running[pkg] > 1, append(e.beside, inv.Beside)
	if n == e.want {
		close(e.all)
		e.want = -1
	}
	wait := e.want != 0
	e.mu.Unlock()
	if wait {
		select {
		case <-e.all:
		case <-time.After(5 * time.Second):
		}
	}
	e.mu.Lock()
	e.running[pkg]--
	e.mu.Unlock()
	if err := os.WriteFile(inv.Results, []byte(pkg+"\n"), 0o600); err != nil {
		return port.Outcome{Status: schema.StatusFailed, ExitCode: 1}
	}
	return port.Outcome{Status: schema.StatusPassed}
}

func TestACutPackageRunsBesideTheOthersAndNeverBesideItself(t *testing.T) {
	lane := []ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{"m/a", "m/b"}}, {Packages: []string{"m/c"}, Run: "^TestX$", Tests: []string{"TestX"}},
		{Packages: []string{"m/d"}, Run: "^TestY$", Tests: []string{"TestY"}}, {Packages: []string{"m/d"}, Run: "^TestZ$/^s$", Tests: []string{"TestZ/s"}}}}}
	run := func(target ciTarget, want int) *overlapExec {
		ex := &overlapExec{running: map[string]int{}, want: want, all: make(chan struct{})}
		env := Env{Now: time.Now, Temp: t.TempDir(), Registry: Registry{Executors: map[string]port.Executor{"local": ex}}}
		target.step, target.flags = port.Step{ID: "test"}, "-count=1"
		var rec ci.Record
		stream, _, err := runShard(t.Context(), env, target, lane, t.TempDir(), 0, false, &rec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if string(stream) != "m/b\nm/c\nm/d\nm/d\n" {
			t.Fatalf("stream %q, want the commands in plan order", stream)
		}
		if len(rec.Lanes) != 1 || len(rec.ExitCodes) != 4 {
			t.Fatalf("%d lanes, exit codes %v", len(rec.Lanes), rec.ExitCodes)
		}
		return ex
	}
	if ex := run(ciTarget{}, 3); ex.most != 3 || ex.twice || slices.Contains(ex.beside, false) {
		t.Errorf("at most %d commands at once, one package twice at once: %v, beside %v; want the whole packages, m/c and m/d at once", ex.most, ex.twice, ex.beside)
	}
	if ex := run(ciTarget{packageLimit: true}, 0); ex.most != 1 || slices.Contains(ex.beside, true) {
		t.Errorf("with -p in the flags %d commands ran at once, beside %v", ex.most, ex.beside)
	}
}
