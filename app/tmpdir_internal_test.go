package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

const (
	worstRoot       = "/tmp/v99999"
	goTempDirName   = 64
	goTempDirDigits = 10
	socketTail      = "/001/s.sock"
	linuxSunPathMax = 107
)

func TestStepTmpdirsLeaveRoomForAUnixSocketUnderATestName(t *testing.T) {
	long := filepath.Join("/home/runner/work", strings.Repeat("a-very-long-project-name-", 4), "checkout")
	for name, dir := range map[string]string{"short project": "/work/p", "long project": long} {
		for _, gate := range []string{"ci", "check", strings.Repeat("a-very-long-gate-name-", 4)} {
			r := newStepRunner(Env{Dir: dir}, nil, port.RunDir{Name: "20261211-000000-run-name-that-is-long", Path: "/x"})
			r.gate = gate
			slot := filepath.Join(r.slotBase(worstRoot, port.Step{}), "63")
			fresh := r.freshTmp(worstRoot, "test#shard12.34-a-long-step-identifier")
			for kind, path := range map[string]string{"slot": slot, "fresh": fresh} {
				socket := path + "/" + strings.Repeat("N", goTempDirName+goTempDirDigits) + socketTail
				if len(socket) > linuxSunPathMax {
					t.Fatalf("%s %s of %s, gate %q: %d bytes in %s, want at most %d", kind, path, name, gate, len(socket), socket, linuxSunPathMax)
				}
			}
		}
	}
}

func TestSlotTmpdirIsStablePerProjectAndGate(t *testing.T) {
	a := newStepRunner(Env{Dir: "/work/p"}, nil, port.RunDir{})
	a.gate = "ci"
	b := newStepRunner(Env{Dir: "/work/p"}, nil, port.RunDir{})
	b.gate = "ci"
	other := newStepRunner(Env{Dir: "/work/q"}, nil, port.RunDir{})
	other.gate = "ci"
	gate := newStepRunner(Env{Dir: "/work/p"}, nil, port.RunDir{})
	gate.gate = "check"
	base := a.slotBase(worstRoot, port.Step{})
	if base != b.slotBase(worstRoot, port.Step{}) || base == other.slotBase(worstRoot, port.Step{}) || base == gate.slotBase(worstRoot, port.Step{}) {
		t.Fatalf("slot base %s must repeat for one project and gate and differ for another project or gate", base)
	}
}

func TestAShardOfTheEngineKeepsTheTMPDIROfTheGoTestItStandsFor(t *testing.T) {
	exe := ci.Quote(self())
	one := exe + " go-test " + gotestsplit.EngineWord + " -json m/a"
	for command, want := range map[string]bool{
		one + resultsRedirect: true,
		exe + " go-test " + gotestsplit.EngineWord + " " + gotestsplit.ReuseWord + " -json 'm/a b'" + resultsRedirect: true,
		"{ s=0; " + one + " || s=$?; " + one + " || s=$?; exit $s; }" + resultsRedirect:                               true,
		"go test ./...":           true,
		one + " && ./other":       false,
		"/bin/other go-test m/a":  false,
		exe + " run":              false,
		one + " -exec ./wrap m/b": false,
	} {
		if got := plainGoTest(port.Step{Run: []string{command}}); got != want {
			t.Errorf("%q: runs nothing but go test %v, want %v", command, got, want)
		}
	}
}
