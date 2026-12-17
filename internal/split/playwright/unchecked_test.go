package playwright_test

import (
	"net"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestASpecThatMayAskSomethingNoKeyHoldsIsNamed(t *testing.T) {
	origins := []string{"http://localhost:3000"}
	for name, c := range map[string]struct {
		text    string
		outside []string
		want    string
	}{
		"plain":                    {"test('a', async ({ page }) => { await page.goto('/') })", []string{"pkg:@playwright/test", "node:fs", "node:path"}, ""},
		"a comment with a link":    {"// see https://playwright.dev/docs/intro\nconst x = 1 /* https://example.com */\n", nil, ""},
		"the server of the config": {"fetch('http://localhost:3000/api')", nil, ""},
		"an svg namespace":         {"'http://www.w3.org/2000/svg'", nil, ""},
		"another port":             {"fetch('http://localhost:8080/api')", nil, "localhost:8080"},
		"another machine":          {"page.goto('https://staging.example.com/')", nil, "staging.example.com"},
		"a program":                {"", []string{"node:child_process"}, "child_process"},
		"a database client":        {"", []string{"pkg:pg"}, "pg"},
		"the temp folder":          {"readFileSync(os.tmpdir() + '/n')", []string{"node:fs", "node:os"}, "outside the checkout"},
		"the home folder":          {"readFileSync(process.env.HOME + '/x')", []string{"node:fs"}, "outside the checkout"},
	} {
		got := playwright.Unchecked([]string{c.text}, c.outside, origins)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestAServerThisRunDoesNotStartIsForeign(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://" + l.Addr().String()
	if got := playwright.ForeignServer(t.Context(), []string{origin}); !strings.Contains(got, "already answers") {
		t.Fatalf("a server that listens: %q", got)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if got := playwright.ForeignServer(t.Context(), []string{origin}); got != "" {
		t.Fatalf("a free port: %q", got)
	}
	if got := playwright.ForeignServer(t.Context(), []string{"https://staging.example.com"}); !strings.Contains(got, "does not start") {
		t.Fatalf("another machine: %q", got)
	}
}
