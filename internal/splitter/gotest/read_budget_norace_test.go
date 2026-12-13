//go:build !race

package gotest_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/versatile-sh/vtc/internal/splitter/gotest"
)

func TestReadDecodesResultLinesWithinAnAllocationBudget(t *testing.T) {
	data := resultStream(10, 200)
	lines := bytes.Count(data, []byte("\n"))
	allocs := testing.AllocsPerRun(5, func() {
		got, err := gotest.Splitter{}.Read(bytes.NewReader(data), io.Discard)
		if err != nil || len(got.Tests) != 2000 || len(got.Times) != 2010 {
			t.Fatalf("read %d tests and %d times, err %v", len(got.Tests), len(got.Times), err)
		}
	})
	if perLine := allocs / float64(lines); perLine > 3 {
		t.Fatalf("Read made %.0f allocations for %d lines, %.2f a line; the budget is 3 a line (no reflection, names interned)", allocs, lines, perLine)
	}
}
