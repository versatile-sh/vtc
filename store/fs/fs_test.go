package fs_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/versatile-sh/gate-engine/port"
	"github.com/versatile-sh/gate-engine/schema"
	"github.com/versatile-sh/gate-engine/store/fs"
)

func TestRunsAreNeverOverwritten(t *testing.T) {
	s := fs.Store{Root: filepath.Join(t.TempDir(), "runs")}
	first, err := s.Create("20260101T000000Z-abc-serial")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(first, schema.Report{Schema: 1, Name: first.Name, Gate: "first"}); err != nil {
		t.Fatal(err)
	}
	second, err := s.Create("20260101T000000Z-abc-serial")
	if err != nil {
		t.Fatal(err)
	}
	third, err := s.Create("20260101T000000Z-abc-serial")
	if err != nil {
		t.Fatal(err)
	}
	if second.Name != "20260101T000000Z-abc-serial-2" || third.Name != "20260101T000000Z-abc-serial-3" {
		t.Fatalf("names %s %s", second.Name, third.Name)
	}
	r, _, err := s.Load(first.Name)
	if err != nil || r.Gate != "first" {
		t.Fatalf("first run changed: %+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(second.Path, "steps")); err != nil {
		t.Fatal(err)
	}
}

func TestLatestAndLoadByPath(t *testing.T) {
	s := fs.Store{Root: filepath.Join(t.TempDir(), "runs")}
	if _, _, err := s.Latest(); !errors.Is(err, port.ErrNotFound) {
		t.Fatalf("empty store: %v", err)
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, name := range []string{"b", "a", "c"} {
		d, err := s.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		offset := []time.Duration{2, 3, 1}[i] * time.Minute
		if err := s.Save(d, schema.Report{Schema: 1, Name: d.Name, Start: start.Add(offset)}); err != nil {
			t.Fatal(err)
		}
	}
	r, dir, err := s.Latest()
	if err != nil || r.Name != "a" || dir.Name != "a" {
		t.Fatalf("latest %s %v", r.Name, err)
	}
	if r, _, err := s.Load(filepath.Join(s.Root, "c", fs.ReportFile)); err != nil || r.Name != "c" {
		t.Fatalf("load by report path: %v", err)
	}
	if _, _, err := s.Load("missing"); !errors.Is(err, port.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestTailReturnsTheLastLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	if err := os.WriteFile(path, []byte("1\n2\n3\n4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines, err := fs.Tail(path, 2)
	if err != nil || len(lines) != 2 || lines[0] != "3" || lines[1] != "4" {
		t.Fatalf("tail %v %v", lines, err)
	}
}
