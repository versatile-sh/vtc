package gotest_test

import (
	"bytes"
	"fmt"
	"io"
	"testing"

	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

func resultStream(pkgs, tests int) []byte {
	var b bytes.Buffer
	for p := range pkgs {
		pkg := fmt.Sprintf("example.com/m/pkg%03d", p)
		fmt.Fprintf(&b, `{"Action":"start","Package":%q}`+"\n", pkg)
		for t := range tests {
			name := fmt.Sprintf("TestUnit%04d", t)
			fmt.Fprintf(&b, `{"Action":"run","Package":%q,"Test":%q}`+"\n", pkg, name)
			fmt.Fprintf(&b, `{"Action":"output","Package":%q,"Test":%q,"Output":"=== RUN   %s\n"}`+"\n", pkg, name, name)
			fmt.Fprintf(&b, `{"Action":"output","Package":%q,"Test":%q,"Output":"--- PASS: %s (0.01s)\n"}`+"\n", pkg, name, name)
			fmt.Fprintf(&b, `{"Action":"pass","Package":%q,"Test":%q,"Elapsed":0.01}`+"\n", pkg, name)
		}
		fmt.Fprintf(&b, `{"Action":"output","Package":%q,"Output":"ok  \t%s\t1.000s\n"}`+"\n", pkg, pkg)
		fmt.Fprintf(&b, `{"Action":"pass","Package":%q,"Elapsed":1}`+"\n", pkg)
	}
	return b.Bytes()
}

func TestReadDecodesEachResultLineOnceWithinAnAllocationBudget(t *testing.T) {
	data := resultStream(10, 200)
	lines := bytes.Count(data, []byte("\n"))
	allocs := testing.AllocsPerRun(5, func() {
		got, err := gotest.Splitter{}.Read(bytes.NewReader(data), io.Discard)
		if err != nil || len(got.Tests) != 2000 || len(got.Times) != 2010 {
			t.Fatalf("read %d tests and %d times, err %v", len(got.Tests), len(got.Times), err)
		}
	})
	if perLine := allocs / float64(lines); perLine > 5 {
		t.Fatalf("Read made %.0f allocations for %d lines, %.2f a line; the budget is 5 a line (one decode per line)", allocs, lines, perLine)
	}
}

func BenchmarkReadResults(b *testing.B) {
	data := resultStream(50, 500)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := (gotest.Splitter{}).Read(bytes.NewReader(data), io.Discard); err != nil {
			b.Fatal(err)
		}
	}
}
