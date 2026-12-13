package cover_test

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/report/cover"
)

func TestParseAndFormatSortsByFileThenPosition(t *testing.T) {
	in := "mode: count\n" +
		"b.go:1.5,2.2 1 1\n" +
		"a.go:1.1,4.2 2 3\n" +
		"a.go:1.8,2.1 1 4\n" +
		"C:/a.go:3.1,3.2 1 0\n"
	got := formatMerged(t, in)
	want := "mode: count\n" +
		"C:/a.go:3.1,3.2 1 0\n" +
		"a.go:1.8,2.1 1 4\n" +
		"a.go:1.1,4.2 2 3\n" +
		"b.go:1.5,2.2 1 1\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestMergeSetKeepsMaxAndCountSums(t *testing.T) {
	left := "mode: set\np.go:1.1,2.2 1 0\np.go:4.1,5.2 1 1\n"
	right := "mode: set\np.go:1.1,2.2 1 1\np.go:4.1,5.2 1 1\n"
	if got := mergeTexts(t, left, right); got != "mode: set\np.go:1.1,2.2 1 1\np.go:4.1,5.2 1 1\n" {
		t.Fatalf("set: %q", got)
	}
	left = "mode: count\np.go:1.1,2.2 1 2\n"
	right = "mode: count\np.go:1.1,2.2 1 3\n"
	if got := mergeTexts(t, left, right); got != "mode: count\np.go:1.1,2.2 1 5\n" {
		t.Fatalf("count: %q", got)
	}
	left = "mode: atomic\np.go:1.1,2.2 1 2\n"
	right = "mode: atomic\np.go:1.1,2.2 1 3\n"
	if got := mergeTexts(t, left, right); got != "mode: atomic\np.go:1.1,2.2 1 5\n" {
		t.Fatalf("atomic: %q", got)
	}
}

func TestMergeRejectsMixedModesAndNumStmt(t *testing.T) {
	_, err := cover.Merge([]cover.Profile{
		profile(cover.ModeSet, block("a.go", 1, 1)),
		profile(cover.ModeCount, block("a.go", 1, 1)),
	})
	if !errors.Is(err, cover.ErrMixedMode) {
		t.Fatalf("mixed mode: %v", err)
	}
	bad := block("a.go", 1, 1)
	bad.NumStmt = 9
	_, err = cover.Merge([]cover.Profile{
		profile(cover.ModeCount, block("a.go", 1, 1)),
		profile(cover.ModeCount, bad),
	})
	if !errors.Is(err, cover.ErrNumStmt) {
		t.Fatalf("numStmt: %v", err)
	}
}

func TestMergeRejectsEmptyInputAndCountOverflow(t *testing.T) {
	_, err := cover.Merge(nil)
	if !errors.Is(err, cover.ErrNoProfiles) {
		t.Fatalf("empty: %v", err)
	}
	full := block("a.go", math.MaxInt, 1)
	_, err = cover.Merge([]cover.Profile{
		profile(cover.ModeCount, full),
		profile(cover.ModeCount, full),
	})
	if err == nil || !errors.Is(err, cover.ErrFormat) {
		t.Fatalf("overflow: %v", err)
	}
}

func TestParseRejectsBadProfiles(t *testing.T) {
	for _, in := range []string{
		"",
		"mode: trace\n",
		"mode:set\n",
		"mode: count\nnot a block\n",
		"mode: count\na.go:1.1,2.2 1 -1\n",
		"mode: count\n:1.1,2.2 1 0\n",
	} {
		_, err := cover.Parse(strings.NewReader(in))
		if !errors.Is(err, cover.ErrFormat) {
			t.Fatalf("%q: %v", in, err)
		}
	}
}

func TestMergePathsReadsProfilesAndRejectsAnEmptyPath(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.out")
	second := filepath.Join(dir, "b.out")
	writeFile(t, first, "mode: count\np.go:1.1,2.2 1 1\n")
	writeFile(t, second, "mode: count\np.go:1.1,2.2 1 4\nq.go:3.1,4.2 2 1\n")
	got, err := cover.MergePaths(t.Context(), []string{second, first})
	if err != nil {
		t.Fatal(err)
	}
	text := formatProfile(t, got)
	want := "mode: count\np.go:1.1,2.2 1 5\nq.go:3.1,4.2 2 1\n"
	if text != want {
		t.Fatalf("got\n%s\nwant\n%s", text, want)
	}
	if _, err := cover.MergePaths(t.Context(), nil); !errors.Is(err, cover.ErrNoProfiles) {
		t.Fatalf("nil paths: %v", err)
	}
	if _, err := cover.MergePaths(t.Context(), []string{""}); !errors.Is(err, cover.ErrFormat) {
		t.Fatalf("empty path: %v", err)
	}
	if _, err := cover.MergePaths(t.Context(), []string{filepath.Join(dir, "missing.out")}); err == nil {
		t.Fatal("missing file returned a profile")
	}
}

func formatMerged(t *testing.T, text string) string {
	t.Helper()
	profile, err := cover.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := cover.Merge([]cover.Profile{profile})
	if err != nil {
		t.Fatal(err)
	}
	return formatProfile(t, merged)
}

func mergeTexts(t *testing.T, texts ...string) string {
	t.Helper()
	profiles := make([]cover.Profile, 0, len(texts))
	for _, text := range texts {
		profile, err := cover.Parse(strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		profiles = append(profiles, profile)
	}
	merged, err := cover.Merge(profiles)
	if err != nil {
		t.Fatal(err)
	}
	return formatProfile(t, merged)
}

func formatProfile(t *testing.T, profile cover.Profile) string {
	t.Helper()
	var buf bytes.Buffer
	if err := cover.Format(&buf, profile); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func profile(mode cover.Mode, blocks ...cover.Block) cover.Profile {
	return cover.Profile{Mode: mode, Blocks: blocks}
}

func block(file string, count, numStmt int) cover.Block {
	return cover.Block{
		File: file, StartLine: 1, StartCol: 1, EndLine: 2, EndCol: 2,
		NumStmt: numStmt, Count: count,
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
