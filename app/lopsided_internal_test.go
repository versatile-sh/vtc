package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func shardsOf(ms ...int64) []ci.Shard {
	out := make([]ci.Shard, len(ms))
	for i, v := range ms {
		out[i] = ci.Shard{Index: i, EstimateMS: v}
	}
	return out
}

func TestThePlanWarnsWhenOneShardIsMoreThanTwiceTheMedian(t *testing.T) {
	w := lopsidedShardWarning(shardsOf(100000, 1800000, 120000, 90000))
	if !strings.Contains(w, "shard 1") || !strings.Contains(w, "warning") {
		t.Fatalf("warning %q, want one naming shard 1", w)
	}
}

func TestThePlanStaysQuietForBalancedOrTinyPlans(t *testing.T) {
	for _, s := range [][]ci.Shard{shardsOf(100, 110, 120, 90), shardsOf(100, 5000), shardsOf(100, 200, 250), shardsOf()} {
		if w := lopsidedShardWarning(s); w != "" {
			t.Fatalf("warning %q for %v, want none", w, s)
		}
	}
}

func TestAShardThatFailsWithoutAFailedTestPrintsTheTailOfItsLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.log")
	if err := os.WriteFile(path, []byte("$ go test ./...\nok a\n\nsh: -c: line 1: unexpected EOF\nexit status 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := logTail(path, 2)
	if len(got) != 2 || got[0] != "sh: -c: line 1: unexpected EOF" || got[1] != "exit status 2" {
		t.Fatalf("tail %q, want the last two lines without the command echoes", got)
	}
	if logTail(filepath.Join(t.TempDir(), "none"), 2) != nil {
		t.Fatal("a missing log has no tail")
	}
}
