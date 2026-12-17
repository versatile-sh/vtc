package app

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/port"
)

func TestWithWebServerLocksSerializesTheShardsOfAFixedPortServer(t *testing.T) {
	dir := t.TempDir()
	config := "export default {\n  webServer: {\n    reuseExistingServer: false,\n    url: 'http://localhost:4000',\n  },\n};\n"
	if err := os.WriteFile(filepath.Join(dir, "playwright.config.mjs"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	g := port.Gate{Steps: []port.Step{
		{ID: "e2e", Split: &port.Split{By: "playwright"}, Locks: []string{"db"}},
		{ID: "unit", Split: &port.Split{By: "gotest"}},
	}}
	var warn bytes.Buffer
	got := withWebServerLocks(Env{Dir: dir}, g, &warn)
	if !slices.Equal(got.Steps[0].Locks, []string{"db", webServerLock}) || len(got.Steps[1].Locks) != 0 {
		t.Fatalf("locks %v / %v", got.Steps[0].Locks, got.Steps[1].Locks)
	}
	if len(g.Steps[0].Locks) != 1 {
		t.Fatal("the input gate was changed")
	}
	if !strings.Contains(warn.String(), "playwright.config.mjs:3") {
		t.Fatalf("warning %q", warn.String())
	}
}

func TestWithWebServerLocksSerializesShardsThatWouldReuseEachOthersServer(t *testing.T) {
	for name, config := range map[string]string{
		"the template of Playwright":  "export default {\n  webServer: { command: 'npm start', url: 'http://localhost:3000', reuseExistingServer: !process.env.CI },\n};\n",
		"a port from the environment": "const port = Number(process.env.PORT);\nexport default {\n  webServer: { command: 'npm start', url: `http://localhost:${port}`, reuseExistingServer: true },\n};\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "playwright.config.mjs"), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			g := port.Gate{Steps: []port.Step{{ID: "e2e", Split: &port.Split{By: "playwright"}}}}
			if got := withWebServerLocks(Env{Dir: dir}, g, nil); !slices.Equal(got.Steps[0].Locks, []string{webServerLock}) {
				t.Fatalf("locks %v: two shards would start a server on one port", got.Steps[0].Locks)
			}
		})
	}
}

func TestLockWebServerLocksALazilyExpandedStep(t *testing.T) {
	dir := t.TempDir()
	config := "export default {\n  webServer: { reuseExistingServer: false, port: 4000 },\n};\n"
	if err := os.WriteFile(filepath.Join(dir, "playwright.config.mjs"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	step := port.Step{ID: "e2e", Split: &port.Split{By: "playwright"}}
	if got := lockWebServer(Env{Dir: dir}, step, nil); !slices.Equal(got.Locks, []string{webServerLock}) {
		t.Fatalf("locks %v", got.Locks)
	}
	if got := lockWebServer(Env{Dir: dir}, lockWebServer(Env{Dir: dir}, step, nil), nil); len(got.Locks) != 1 {
		t.Fatalf("locked twice: %v", got.Locks)
	}
}
