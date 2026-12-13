package vxc

import (
	"os"
	"slices"
	"testing"

	"github.com/versatile-sh/vxc/test/envx"
)

func TestScopedLaysTheStepEnvOverTheEnvironAndLeavesTheProcessAlone(t *testing.T) {
	t.Setenv("VTC_ENGINE_KEPT", "process")
	before := os.Environ()
	ctx := scoped(t.Context(), []string{"VTC_ENGINE_KEPT=before", "OTHER=1"}, map[string]string{"VTC_ENGINE_KEPT": "step", "VTC_ENGINE_ADDED": "step"})
	got, ok := envx.From(ctx)
	want := []string{"OTHER=1", "VTC_ENGINE_ADDED=step", "VTC_ENGINE_KEPT=step"}
	if !ok || !slices.Equal(got, want) {
		t.Fatalf("environment %q, want %q", got, want)
	}
	if !slices.Equal(before, os.Environ()) {
		t.Fatal("the process environment changed")
	}
}

func TestScopedWithNeitherEnvironNorStepEnvIsTheContextItself(t *testing.T) {
	ctx := t.Context()
	if scoped(ctx, nil, nil) != ctx {
		t.Fatal("a scope was added")
	}
}
