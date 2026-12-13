package gitrepo_test

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/gitrepo"
)

func TestAFirstHeadOfAManyFileTreeAllocatesNoBufferPerFile(t *testing.T) {
	files := map[string]string{}
	for i := range 200 {
		files[fmt.Sprintf("src/f%03d.go", i)] = strings.Repeat("x", 1000+i)
	}
	dir := committed(t, files)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	g, ok := gitrepo.Repo{}.Head(t.Context(), dir)
	runtime.ReadMemStats(&after)
	if !ok || g.Tree == "" {
		t.Fatalf("Head = %+v, %v", g, ok)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 2<<20 {
		t.Fatalf("hashing 200 small files allocated %d bytes: a read buffer per file is back", used)
	}
}
