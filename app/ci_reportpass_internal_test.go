package app

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/vtc/internal/report/junit"
	"github.com/versatile-sh/vtc/internal/split/ci"
)

func TestAShardWritesBothReportsFromOneReadingOfItsStream(t *testing.T) {
	const lines = 5000
	var b bytes.Buffer
	for i := range lines {
		fmt.Fprintf(&b, "{\"Time\":\"2026-12-17T01:00:01Z\",\"Action\":\"output\",\"Package\":\"m/a\",\"Test\":\"TestLoud\",\"Output\":\"line %d\\n\"}\n", i)
	}
	b.WriteString("{\"Action\":\"pass\",\"Package\":\"m/a\",\"Test\":\"TestLoud\",\"Elapsed\":1}\n{\"Action\":\"pass\",\"Package\":\"m/a\",\"Elapsed\":1}\n")
	dir := t.TempDir()
	both := shardReportPaths{junit: filepath.Join(dir, "j.xml"), summary: filepath.Join(dir, "s.md")}
	allocs := testing.AllocsPerRun(2, func() {
		if err := writeShardReports(ci.Plan{}, ci.Record{}, b.Bytes(), "PASS", junit.Options{}, both); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 2*lines {
		t.Fatalf("%.1f allocations per line of the stream, want at most 2 for both reports together", allocs/lines)
	}
}
