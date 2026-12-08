package watch

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func write(tb testing.TB, root, rel, body string) {
	tb.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		tb.Fatal(err)
	}
}

func TestPollerEmitsCreatedChangedAndRemovedFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.txt", "a")
	write(t, root, "c.txt", "c")
	ticks := make(chan time.Time)
	ready := make(chan struct{})
	p := Poller{Root: root, Skip: func(dir string) bool { return dir == ".shinsoku" || dir == "node_modules" },
		Ticker: func(time.Duration) (<-chan time.Time, func()) { close(ready); return ticks, func() {} }}
	batches := make(chan []string, 4)
	done := make(chan error)
	go func() { done <- p.Watch(t.Context(), func(paths []string) { batches <- paths }) }()
	<-ready
	write(t, root, "a.txt", "a longer")
	write(t, root, "sub/b.txt", "b")
	if err := os.Remove(filepath.Join(root, "c.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".git/index", "x")
	write(t, root, ".shinsoku/runs/r/report.json", "x")
	write(t, root, "node_modules/m/i.js", "x")
	ticks <- time.Time{}
	if got, want := <-batches, []string{"a.txt", "c.txt", "sub/b.txt"}; !slices.Equal(got, want) {
		t.Fatalf("batch %v, want %v", got, want)
	}
	ticks <- time.Time{}
	write(t, root, "sub/b.txt", "bb")
	ticks <- time.Time{}
	if got, want := <-batches, []string{"sub/b.txt"}; !slices.Equal(got, want) {
		t.Fatalf("batch %v, want %v: a quiet tick emits nothing", got, want)
	}
}

func BenchmarkSnapshot5000Files(b *testing.B) {
	root := b.TempDir()
	for d := range 50 {
		for f := range 100 {
			write(b, root, fmt.Sprintf("pkg%02d/file%03d.go", d, f), "package p\n")
		}
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	p := Poller{Root: root}
	b.ReportAllocs()
	for b.Loop() {
		s, err := p.snapshot(r.FS())
		if err != nil || len(s) != 5000 {
			b.Fatalf("%d files, %v", len(s), err)
		}
	}
}
