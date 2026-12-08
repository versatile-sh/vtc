package tooladmit

import (
	"runtime"
	"testing"
)

func waiting(g *Gate, n int) {
	for {
		g.mu.Lock()
		q := len(g.queue)
		g.mu.Unlock()
		if q == n {
			return
		}
		runtime.Gosched()
	}
}

func TestGateNeverHoldsMoreCompilesThanItsSlots(t *testing.T) {
	g := NewGate(2)
	var releases []func(int64)
	for range 2 {
		r, ok := g.Acquire(nil, "compile")
		if !ok {
			t.Fatal("refused")
		}
		releases = append(releases, r)
	}
	third := make(chan func(int64))
	go func() {
		r, _ := g.Acquire(nil, "compile")
		third <- r
	}()
	waiting(g, 1)
	if s := g.Stats(); s.MostHeld != 2 || s.Waited != 1 {
		t.Fatalf("stats %+v, want 2 held and the third waiting", s)
	}
	releases[0](100)
	(<-third)(100)
	releases[1](100)
	if s := g.Stats(); s.Actions != 3 || s.MostHeld != 2 || s.Median["compile"] != 100 {
		t.Fatalf("stats %+v", s)
	}
}

func TestALinkWeighsItsMeasuredPeakInCompiles(t *testing.T) {
	g := NewGate(4)
	for tool, kib := range map[string]int64{"compile": 100, "link": 300} {
		r, _ := g.Acquire(nil, tool)
		r(kib)
	}
	link, _ := g.Acquire(nil, "link")
	compile, _ := g.Acquire(nil, "compile")
	second := make(chan func(int64))
	go func() {
		r, _ := g.Acquire(nil, "compile")
		second <- r
	}()
	waiting(g, 1)
	link(0)
	(<-second)(0)
	compile(0)
	if s := g.Stats(); s.MostHeld != 4 {
		t.Fatalf("most held %v, want a link of 3 compiles and one compile", s.MostHeld)
	}
}

func TestAnActionHeavierThanTheSlotsRunsAlone(t *testing.T) {
	g := NewGate(1)
	for tool, kib := range map[string]int64{"compile": 100, "link": 900} {
		r, _ := g.Acquire(nil, tool)
		r(kib)
	}
	r, ok := g.Acquire(nil, "link")
	if !ok {
		t.Fatal("an idle gate must admit any action")
	}
	r(0)
}

func TestAWaitGivesUpWhenStopped(t *testing.T) {
	g := NewGate(1)
	held, _ := g.Acquire(nil, "compile")
	stop := make(chan struct{})
	close(stop)
	if _, ok := g.Acquire(stop, "compile"); ok {
		t.Fatal("a cancelled wait was admitted")
	}
	held(0)
	r, ok := g.Acquire(nil, "compile")
	if !ok {
		t.Fatal("the gate kept the cancelled wait")
	}
	r(0)
}

func TestOnlyCompileLinkAndVetActionsWait(t *testing.T) {
	tool := "/go/pkg/tool/linux_amd64/"
	cases := map[string]struct {
		args  []string
		gated bool
	}{
		"compile":   {[]string{tool + "compile", "-o", "x.a"}, true},
		"link":      {[]string{tool + "link", "-o", "x"}, true},
		"vet":       {[]string{tool + "vet", "vet.cfg"}, true},
		"asm":       {[]string{tool + "asm", "x.s"}, false},
		"version":   {[]string{tool + "compile", "-V=full"}, false},
		"vet flags": {[]string{tool + "vet", "-flags"}, false},
	}
	for name, c := range cases {
		if got := Gated(c.args); got != c.gated {
			t.Errorf("%s: gated %v, want %v", name, got, c.gated)
		}
	}
	if !IsTool(tool+"compile") || IsTool("compile") || IsTool("/usr/bin/run") {
		t.Fatal("IsTool must accept only <GOROOT>/pkg/tool/<os_arch>/<name>")
	}
}
