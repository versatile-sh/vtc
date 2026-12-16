package app

import (
	"testing"

	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
)

func TestTheDebugWordAndTheEnvironmentBothAskForDebug(t *testing.T) {
	o, rest := engineWords([]string{gotestsplit.DebugWord, "-json", "m/a"})
	if !o.debug || len(rest) != 2 || rest[0] != "-json" {
		t.Fatalf("options %+v, rest %q: want debug set and the go test words left", o, rest)
	}
	for _, c := range []struct {
		environ []string
		want    bool
	}{{nil, false}, {[]string{"VTC_DEBUG=0"}, false}, {[]string{"VTC_DEBUG=1"}, true}} {
		if got := debugFromEnv(c.environ); got != c.want {
			t.Errorf("environment %q: debug %v, want %v", c.environ, got, c.want)
		}
	}
}
