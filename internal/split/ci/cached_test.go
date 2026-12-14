package ci_test

import (
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func TestAStreamCountsEachPackageReplayedFromTheTestCacheOnce(t *testing.T) {
	stream := `{"Action":"output","Package":"m/a","Output":"ok  \tm/a\t(cached)\n"}
{"Action":"pass","Package":"m/a","Elapsed":0}
{"Action":"output","Package":"m/a","Output":"ok  \tm/a\t(cached)\n"}
{"Action":"output","Package":"m/b","Output":"ok  \tm/b\t(cached)\tcoverage: 50.0% of statements\n"}
{"Action":"pass","Package":"m/b","Elapsed":0}
{"Action":"output","Package":"m/c","Output":"ok  \tm/c\t0.012s\n"}
{"Action":"pass","Package":"m/c","Elapsed":0.012}
{"Action":"output","Package":"m/c","Test":"TestCached","Output":"    (cached) in a test name\n"}
`
	s, err := ci.ReadStream([]byte(stream))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Cached(); got != 2 {
		t.Fatalf("Cached() = %d, want 2: m/a once and m/b with its coverage note, never m/c", got)
	}
}
