package playwright_test

import (
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestTheEnvironmentOfThisProcessIsNeverReplacedByAFewVariables(t *testing.T) {
	if got := playwright.WithBins(nil, t.TempDir()); got != nil {
		t.Fatalf("WithBins made %v of nil, with which a program starts in the environment of this process", got)
	}
	if got := playwright.ReportFolders(nil, t.TempDir()); got != nil {
		t.Fatalf("ReportFolders made %v of nil, with which a program starts in the environment of this process", got)
	}
	given := []string{"PATH=/usr/bin", "HOME=/home/u"}
	if got := playwright.ReportFolders(given, "/r"); len(got) <= len(given) || !slices.Equal(got[:2], given) {
		t.Fatalf("ReportFolders keeps not what it was given: %v", got)
	}
}
