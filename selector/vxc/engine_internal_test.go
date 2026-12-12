package vxc

import (
	"os"
	"testing"
)

func TestWithEnvSetsTheStepEnvDuringTheCallAndRestoresIt(t *testing.T) {
	t.Setenv("VTC_ENGINE_KEPT", "before")
	environ := []string{"VTC_ENGINE_KEPT=before"}
	var kept, added string
	withEnv(environ, map[string]string{"VTC_ENGINE_KEPT": "step", "VTC_ENGINE_ADDED": "step"}, func() {
		kept, added = os.Getenv("VTC_ENGINE_KEPT"), os.Getenv("VTC_ENGINE_ADDED")
	})
	if kept != "step" || added != "step" {
		t.Fatalf("during the call: %q %q", kept, added)
	}
	if got := os.Getenv("VTC_ENGINE_KEPT"); got != "before" {
		t.Fatalf("a variable the step overrides is restored: %q", got)
	}
	if _, set := os.LookupEnv("VTC_ENGINE_ADDED"); set {
		t.Fatal("a variable the step adds is removed")
	}
}
