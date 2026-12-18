package playwright_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestAReporterOfTheConfigIsKeptOrRefused(t *testing.T) {
	l := playwright.Listing{Reporters: []string{"html", "./gate.ts"}}
	if err := l.LostReporter("1.63.0"); err != nil {
		t.Fatalf("1.63 keeps it: %v", err)
	}
	err := l.LostReporter("1.62.1")
	if !errors.Is(err, playwright.ErrInvalidInput) || !strings.Contains(err.Error(), "./gate.ts") || !strings.Contains(err.Error(), "1.63") {
		t.Fatalf("before 1.63 a shard drops it: %v", err)
	}
	if err := (playwright.Listing{Reporters: []string{"html", "github"}}).LostReporter("1.56.1"); err != nil {
		t.Fatalf("reporters that come with Playwright: %v", err)
	}
}

func TestAddReportersLeavesTheReportersOfTheConfigInPlace(t *testing.T) {
	got := playwright.AddReporters([]string{"npx", "playwright", "test", "--reporter=json,junit,line", "-c", "x.ts"})
	if want := []string{"npx", "playwright", "test", "--add-reporter=json,junit", "-c", "x.ts"}; !slices.Equal(got, want) {
		t.Fatalf("argv %q, want %q", got, want)
	}
	for command, want := range map[string]string{
		`PLAYWRIGHT_JSON_OUTPUT_FILE="$VTC_RESULTS" npx playwright test --reporter=json,line --project a`: ` npx playwright test --add-reporter=json --project a`,
		`PLAYWRIGHT_JSON_OUTPUT_FILE="$VTC_RESULTS" npx playwright test --reporter=json,line`:             ` npx playwright test --add-reporter=json`,
		`PLAYWRIGHT_JSON_OUTPUT_FILE="$VTC_RESULTS" npx playwright test --reporter=json,line; s=$?`:       ` npx playwright test --add-reporter=json; s=$?`,
	} {
		got := playwright.AddReportersInShell(command, true)
		if !strings.HasSuffix(got, want) || !strings.Contains(got, `PLAYWRIGHT_HTML_OUTPUT_DIR="$TMPDIR/`) || !strings.Contains(got, `PLAYWRIGHT_JUNIT_OUTPUT_FILE="$TMPDIR/`) {
			t.Errorf("in a split, %s\nbecame %s", command, got)
		}
		if got, plain := playwright.AddReportersInShell(command, false), `PLAYWRIGHT_JSON_OUTPUT_FILE="$VTC_RESULTS"`+want; got != plain {
			t.Errorf("unsplit, %s\nbecame %s\nwant %s", command, got, plain)
		}
	}
	if got := playwright.AddReportersInShell("printf x", true); got != "printf x" {
		t.Errorf("another command became %s", got)
	}
}
