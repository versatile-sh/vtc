package app

import (
	"strings"
	"testing"
)

func TestPackageLimitRefusesMoreThanOneLane(t *testing.T) {
	limited := ciTarget{packageLimit: true}
	if err := checkPackageLimit(limited, "test", 1, 4); err != nil {
		t.Fatalf("one lane: %v", err)
	}
	if err := checkPackageLimit(ciTarget{}, "test", 3, 4); err != nil {
		t.Fatalf("no -p: %v", err)
	}
	if err := checkPackageLimit(limited, "test", 3, 4); err == nil || !strings.Contains(err.Error(), "-p in its flags") {
		t.Fatalf("three lanes with -p: err = %v, want the refusal", err)
	}
}
