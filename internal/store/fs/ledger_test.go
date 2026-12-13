package fs_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/versatile-sh/vtc/internal/store/fs"
	"github.com/versatile-sh/vtc/schema"
)

func TestLedgerAppendsWholeLines(t *testing.T) {
	l := fs.Ledger{Path: filepath.Join(t.TempDir(), "shadow", "ledger.jsonl")}
	if got, err := l.Load(); err != nil || got != nil {
		t.Fatalf("missing ledger: %v %v", got, err)
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if err := l.Append(schema.ShadowEntry{Schema: schema.LedgerSchema, Gate: "check", Commit: strings.Repeat("c", i+1)}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := l.Load()
	if err != nil || len(got) != 20 {
		t.Fatalf("%d entries, %v", len(got), err)
	}
	f, err := os.OpenFile(l.Path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{broken\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Load(); err == nil || !strings.Contains(err.Error(), "line 21") {
		t.Fatalf("a broken line is named: %v", err)
	}
}
