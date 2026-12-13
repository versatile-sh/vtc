package cover_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/report/cover"
)

func TestShardProfilesMatchTheUnsplitRun(t *testing.T) {
	requireGo(t)
	mod, err := filepath.Abs(filepath.Join("testdata", "mod"))
	if err != nil {
		t.Fatal(err)
	}
	names := listedTests(t, mod, "./...")
	if len(names) < 4 {
		t.Fatalf("fixture listed %d tests", len(names))
	}
	pkgcNames := listedTests(t, mod, "./pkgc")
	for _, mode := range []cover.Mode{cover.ModeSet, cover.ModeCount, cover.ModeAtomic} {
		t.Run(string(mode), func(t *testing.T) {
			work := t.TempDir()
			unsplit := filepath.Join(work, "unsplit.out")
			goTest(t, mod, coverArgs(mode, unsplit, nil, "./...")...)
			byPackage := []string{
				filepath.Join(work, "pkg-a.out"),
				filepath.Join(work, "pkg-b.out"),
			}
			goTest(t, mod, coverArgs(mode, byPackage[0], nil, "./pkga", "./pkgb")...)
			goTest(t, mod, coverArgs(mode, byPackage[1], nil, "./pkgc")...)
			byRun := shardByRun(t, mod, mode, work, "all", "./...", names)
			one := filepath.Join(work, "pkgc.out")
			goTest(t, mod, coverArgs(mode, one, nil, "./pkgc")...)
			oneShards := shardByRun(t, mod, mode, work, "pkgc", "./pkgc", pkgcNames)

			mergedPackages := mergedBytes(t, byPackage...)
			mergedRuns := mergedBytes(t, byRun...)
			folded := foldedBytes(t, unsplit)
			oracle := oracleBytes(t, mod, mode, work)
			if !bytes.Equal(mergedPackages, oracle) {
				t.Fatalf("package shards != unsplit coverage\ngot:\n%swant:\n%s", mergedPackages, oracle)
			}
			if !bytes.Equal(mergedRuns, oracle) {
				t.Fatalf("run shards != unsplit coverage\ngot:\n%swant:\n%s", mergedRuns, oracle)
			}
			if !bytes.Equal(folded, oracle) {
				t.Fatalf("unsplit coverprofile != covdata textfmt\ngot:\n%swant:\n%s", folded, oracle)
			}
			rawOne, err := os.ReadFile(one)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(mergedBytes(t, oneShards...), rawOne) {
				t.Fatalf("pkgc run shards != unsplit pkgc coverprofile\ngot:\n%s\nwant:\n%s", mergedBytes(t, oneShards...), rawOne)
			}
			shape := mustParse(t, mergedPackages)
			if !coversEveryPackage(shape) {
				t.Fatalf("merged profile is missing a package:\n%s", mergedPackages)
			}
			assertCounts(t, mode, shape)
			if funcText(t, mod, unsplit) != funcText(t, mod, writeProfile(t, work, "merged.out", mergedPackages)) {
				t.Fatal("go tool cover -func disagrees between the unsplit profile and the merge")
			}
			html := filepath.Join(work, "cover.html")
			goTool(t, mod, "cover", "-html="+writeProfile(t, work, "html.out", mergedPackages), "-o="+html)
			info, err := os.Stat(html)
			if err != nil || info.Size() == 0 {
				t.Fatalf("go tool cover -html wrote %v", err)
			}
			dirMerge := directoryBytes(t, mod, mode, work)
			if !bytes.Equal(dirMerge, oracle) {
				t.Fatalf("coverage directories != unsplit coverage\ngot:\n%swant:\n%s", dirMerge, oracle)
			}
		})
	}
}

func TestCoverageDirectoryWithoutDataErrors(t *testing.T) {
	requireGo(t)
	_, err := cover.MergePaths(t.Context(), []string{t.TempDir()})
	if err == nil {
		t.Fatal("empty coverage directory was accepted")
	}
}

func coverArgs(mode cover.Mode, profile string, run []string, pkgs ...string) []string {
	args := []string{"test", "-count=1", "-covermode=" + string(mode), "-coverpkg=./...", "-coverprofile=" + profile}
	if len(run) > 0 {
		args = append(args, "-run="+runPattern(run))
	}
	return append(args, pkgs...)
}

func shardByRun(t *testing.T, mod string, mode cover.Mode, work, tag, pkg string, names []string) []string {
	t.Helper()
	slices.Sort(names)
	mid := (len(names) + 1) / 2
	if mid == 0 || mid == len(names) {
		t.Fatalf("%s has nothing to split: %v", pkg, names)
	}
	out := []string{
		filepath.Join(work, tag+"-1.out"),
		filepath.Join(work, tag+"-2.out"),
	}
	goTest(t, mod, coverArgs(mode, out[0], names[:mid], pkg)...)
	goTest(t, mod, coverArgs(mode, out[1], names[mid:], pkg)...)
	return out
}

func runPattern(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = regexp.QuoteMeta(name)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

func listedTests(t *testing.T, mod, pkg string) []string {
	t.Helper()
	out := goTest(t, mod, "test", "-count=1", "-list=^Test", pkg)
	var names []string
	for line := range strings.SplitSeq(string(out), "\n") {
		if strings.HasPrefix(line, "Test") {
			names = append(names, line)
		}
	}
	return names
}

func mergedBytes(t *testing.T, paths ...string) []byte {
	t.Helper()
	profile, err := cover.MergePaths(t.Context(), paths)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := cover.Format(&buf, profile); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func foldedBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := cover.Parse(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := cover.Merge([]cover.Profile{profile})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := cover.Format(&buf, merged); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func oracleBytes(t *testing.T, mod string, mode cover.Mode, work string) []byte {
	t.Helper()
	dir := filepath.Join(work, "oracle-"+string(mode))
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"pkga", "pkgb", "pkgc"} {
		bin := filepath.Join(work, pkg+"-"+string(mode)+".test")
		goTest(t, mod, "test", "-c", "-covermode="+string(mode), "-coverpkg=./...", "-o", bin, "./"+pkg)
		runBin(t, bin, mod, "-test.gocoverdir="+dir)
	}
	return textfmt(t, dir)
}

func directoryBytes(t *testing.T, mod string, mode cover.Mode, work string) []byte {
	t.Helper()
	one := filepath.Join(work, "dir-a-"+string(mode))
	two := filepath.Join(work, "dir-b-"+string(mode))
	if err := os.Mkdir(one, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(two, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"pkga", "pkgb"} {
		bin := filepath.Join(work, pkg+"-"+string(mode)+".test")
		runBin(t, bin, mod, "-test.gocoverdir="+one)
	}
	runBin(t, filepath.Join(work, "pkgc-"+string(mode)+".test"), mod, "-test.gocoverdir="+two)
	return mergedBytes(t, one, two)
}

func textfmt(t *testing.T, dir string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "textfmt.out")
	goTool(t, "", "covdata", "textfmt", "-i", dir, "-o", out)
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustParse(t *testing.T, raw []byte) cover.Profile {
	t.Helper()
	profile, err := cover.Parse(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return profile
}

func coversEveryPackage(profile cover.Profile) bool {
	var pkga, pkgb, pkgc bool
	for _, block := range profile.Blocks {
		pkga = pkga || strings.Contains(block.File, "/pkga/")
		pkgb = pkgb || strings.Contains(block.File, "/pkgb/")
		pkgc = pkgc || strings.Contains(block.File, "/pkgc/")
	}
	return pkga && pkgb && pkgc
}

func assertCounts(t *testing.T, mode cover.Mode, profile cover.Profile) {
	t.Helper()
	maxCount := 0
	for _, block := range profile.Blocks {
		if block.Count > maxCount {
			maxCount = block.Count
		}
		if mode == cover.ModeSet && (block.Count < 0 || block.Count > 1) {
			t.Fatalf("set profile count %d", block.Count)
		}
	}
	if maxCount < 1 {
		t.Fatal("profile covers nothing")
	}
	if mode != cover.ModeSet && maxCount < 2 {
		t.Fatal("count profile never exceeded 1")
	}
}

func funcText(t *testing.T, mod, profile string) string {
	t.Helper()
	return string(goTool(t, mod, "cover", "-func="+profile))
}

func writeProfile(t *testing.T, dir, name string, raw []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func goTest(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	return command(t, dir, "go", args...)
}

func goTool(t *testing.T, dir, tool string, args ...string) []byte {
	t.Helper()
	return command(t, dir, "go", append([]string{"tool", tool}, args...)...)
}

func runBin(t *testing.T, bin, dir string, args ...string) {
	t.Helper()
	command(t, dir, bin, args...)
}

func requireGo(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil || os.Getenv("SHINSOKU_SKIP_GO") != "" {
		t.Skip("go is not on PATH")
	}
}

func command(t *testing.T, dir, name string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s\n%v\n%s", name, strings.Join(args, " "), err, out)
	}
	return out
}
