package app_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

const (
	legacyConfig = "shinsoku.yml"
	legacyState  = ".shinsoku"
)

func TestTheLegacyConfigFileStillWorksAndWarns(t *testing.T) {
	dir := setup(t)
	if err := os.Rename(filepath.Join(dir, "vtc.yml"), filepath.Join(dir, legacyConfig)); err != nil {
		t.Fatal(err)
	}
	r := cli(t, newEnv(t, dir), "ls")
	if r.code != app.ExitOK {
		t.Fatalf("ls with only %s exited %d: %s", legacyConfig, r.code, r.stderr)
	}
	if want := legacyConfig + " is deprecated: rename it to vtc.yml"; !strings.Contains(r.stderr, want) {
		t.Fatalf("stderr %q does not say %q", r.stderr, want)
	}
}

func TestTheCurrentConfigFileWinsOverTheLegacyOneWithoutAWarning(t *testing.T) {
	dir := setup(t)
	if err := os.WriteFile(filepath.Join(dir, legacyConfig), []byte("not: [valid"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, newEnv(t, dir), "ls")
	if r.code != app.ExitOK || strings.Contains(r.stderr, "deprecated") {
		t.Fatalf("ls exited %d with stderr %q", r.code, r.stderr)
	}
	if want := legacyConfig + " is ignored because vtc.yml exists"; !strings.Contains(r.stderr, want) {
		t.Fatalf("stderr %q does not say %q", r.stderr, want)
	}
}

func TestTheLegacyStateFolderIsCopiedOnceAndOnlyTheNewOneIsWritten(t *testing.T) {
	dir := setup(t)
	if err := os.MkdirAll(filepath.Join(dir, legacyState, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, legacyState, "runs", "marker"), []byte("earlier run"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := cli(t, newEnv(t, dir), "ls")
	if first.code != app.ExitOK {
		t.Fatalf("ls exited %d: %s", first.code, first.stderr)
	}
	if want := legacyState + " is deprecated: its contents were copied to .vtc"; !strings.Contains(first.stderr, want) {
		t.Fatalf("stderr %q does not say %q", first.stderr, want)
	}
	got, err := os.ReadFile(filepath.Join(dir, ".vtc", "runs", "marker"))
	if err != nil || string(got) != "earlier run" {
		t.Fatalf("the earlier run was not copied to .vtc: %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".vtc", "runs", "new"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := cli(t, newEnv(t, dir), "ls")
	if strings.Contains(second.stderr, "deprecated") {
		t.Fatalf("the second run warned again: %q", second.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, legacyState, "runs", "new")); err == nil {
		t.Fatal("a file written after the copy reached the legacy folder")
	}
}

func TestTheLegacyStateFolderIsCopiedWhateverCommandComesFirst(t *testing.T) {
	for _, command := range [][]string{{"runs"}, {"history"}, {"compare"}, {"doctor"}} {
		dir := setup(t)
		if err := os.MkdirAll(filepath.Join(dir, legacyState, "runs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, legacyState, "runs", "marker"), []byte("earlier run"), 0o644); err != nil {
			t.Fatal(err)
		}
		cli(t, newEnv(t, dir), command...)
		if _, err := os.Stat(filepath.Join(dir, ".vtc", "runs", "marker")); err != nil {
			t.Errorf("vtc %v as the first command left the earlier runs behind: %v", command, err)
		}
	}
}

func TestALegacyEnvironmentVariableIsReadAsItsNewNameAndWarns(t *testing.T) {
	environ := []string{"PATH=/bin", "SHINSOKU_ENGINE=go", "SHINSOKU_TRACE=t.json", "VTC_TRACE=kept.json", "OTHER=1"}
	got, warnings := app.LegacyEnviron(environ)
	if !slices.Contains(got, "VTC_ENGINE=go") {
		t.Fatalf("SHINSOKU_ENGINE was not mapped to VTC_ENGINE: %v", got)
	}
	if slices.Contains(got, "VTC_TRACE=t.json") {
		t.Fatalf("a legacy value overrode the VTC_TRACE the user set: %v", got)
	}
	if want := []string{"SHINSOKU_ENGINE is deprecated: use VTC_ENGINE"}; !slices.Equal(warnings, want) {
		t.Fatalf("warnings %q, want %q", warnings, want)
	}
	for _, kv := range environ {
		if !slices.Contains(got, kv) {
			t.Fatalf("%q was dropped from the environment", kv)
		}
	}
}

func TestNoUserFacingOutputNamesTheOldCommand(t *testing.T) {
	dir := setup(t)
	env := newEnv(t, dir)
	invocations := [][]string{
		{"--help"}, {"--version"}, {"help"}, {"schema"}, {"explain", "--codes"}, {"config", "schema"}, {"config", "check"},
		{"ls"}, {"plan"}, {"unknown-command"}, {"run", "--no-such-flag"},
	}
	for _, name := range []string{"run", "plan", "init", "compare", "verify", "doctor", "flaky", "explain", "schema", "config", "profile", "report", "runs", "test", "check", "times", "jest", "vitest", "playwright", "shadow", "history", "ls"} {
		invocations = append(invocations, []string{"help", name})
	}
	for _, args := range invocations {
		r := cli(t, env, args...)
		if out := strings.ToLower(r.stdout + r.stderr); strings.Contains(out, "shinsoku") {
			t.Errorf("vtc %s prints the old name:\n%s", strings.Join(args, " "), out)
		}
	}
}
