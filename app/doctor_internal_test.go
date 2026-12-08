package app

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

func TestDoctorRunsGoInTheProjectWithItsEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/doctor\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := Env{Dir: dir, Environ: os.Environ()}
	gomod, err := env.probes().GoEnv(t.Context(), "GOMOD")
	if err != nil {
		t.Fatal(err)
	}
	got, gerr := os.Stat(gomod)
	want, werr := os.Stat(filepath.Join(dir, "go.mod"))
	if gerr != nil || werr != nil || !os.SameFile(got, want) {
		t.Fatalf("go env GOMOD = %q (%v %v); want the project's go.mod", gomod, gerr, werr)
	}
	env.Environ = append(os.Environ(), "GOTOOLCHAIN=not-a-toolchain")
	if v, err := env.probes().GoVersion(t.Context()); err == nil {
		t.Fatalf("go version ignored the project's environment: %q", v)
	}
}

func TestDoctorChecksWritableFoldersWithoutCreatingThem(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "a", "b")
	if !writable(missing) {
		t.Fatal("a missing folder under a writable one was reported not writable")
	}
	if _, err := os.Stat(filepath.Join(root, "a")); !os.IsNotExist(err) {
		t.Fatalf("the check created %s: %v", filepath.Join(root, "a"), err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if writable(filepath.Join(file, "cache")) {
		t.Fatal("a folder under a file was reported writable")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the check left %d entries in %s: %v", len(entries), root, err)
	}
}

func TestVersionKeepsAnLdflagsCommitApartFromTheVCSStamp(t *testing.T) {
	stamp := []debug.BuildSetting{{Key: "vcs.revision", Value: "abcdef0123456789"}, {Key: "vcs.time", Value: "2026-12-01T10:00:00Z"}, {Key: "vcs.modified", Value: "true"}}
	b := buildFrom("1234567890ab", "2026-12-02T00:00:00Z", stamp)
	if b.Commit != "1234567890ab" || b.Dirty || b.CommitTime != "" || b.Date != "2026-12-02T00:00:00Z" {
		t.Fatalf("ldflags build: %+v; the VCS stamp describes another tree", b)
	}
	b = buildFrom("", "", stamp)
	if b.Commit != "abcdef012345" || !b.Dirty || b.CommitTime != "2026-12-01T10:00:00Z" || b.Date != "unknown" {
		t.Fatalf("VCS build: %+v; the commit time is not the build time", b)
	}
}
