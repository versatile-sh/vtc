package playwright_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestFindFixedPortServer(t *testing.T) {
	cases := map[string]struct {
		config string
		line   int
		found  bool
	}{
		"a pinned port with reuse off":        {"export default {\n  webServer: {\n    reuseExistingServer: false,\n    url: 'http://localhost:4000',\n  },\n};\n", 3, true},
		"a pinned port with no reuse setting": {"export default {\n  webServer: {\n    url: 'http://localhost:4000',\n  },\n};\n", 2, true},
		"reuse on":                            {"export default {\n  webServer: {\n    reuseExistingServer: !process.env.CI,\n    port: 3000,\n  },\n};\n", 0, false},
		"no webServer":                        {"export default { workers: 4 };\n", 0, false},
		"a commented line":                    {"export default {\n  // webServer: { reuseExistingServer: false, url: 'http://localhost:4000' },\n  workers: 4,\n};\n", 0, false},
		"a commented block":                   {"export default {\n  /*\n  webServer: { reuseExistingServer: false, port: 3000 },\n  */\n  workers: 4,\n};\n", 0, false},
		"a comment after the real setting":    {"export default {\n  webServer: {\n    reuseExistingServer: false, // fixed\n    url: 'http://localhost:4000',\n  },\n};\n", 3, true},
		"no pinned port":                      {"export default {\n  webServer: { command: 'x', reuseExistingServer: false },\n};\n", 0, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "playwright.config.mjs"), []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
			got, ok := playwright.FindFixedPortServer(dir)
			if ok != c.found || got.Line != c.line {
				t.Fatalf("got %+v %v, want line %d found %v", got, ok, c.line, c.found)
			}
		})
	}
}

func TestShardCommandNeverEntersTheWebServerFileLock(t *testing.T) {
	p := playwright.Plan{Mode: playwright.ModeShard, Shards: []playwright.Shard{{Index: 1, Count: 2}, {Index: 2, Count: 2}}}
	for i := 1; i <= 2; i++ {
		argv, err := p.Command(i, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(argv) < 3 || argv[0] != "npx" || argv[1] != "playwright" || argv[2] != "test" {
			t.Fatalf("shard %d runs %v: a scheduler shard must be a plain playwright test, so it never takes the file lock of shinsoku playwright test under the scheduler lock", i, argv)
		}
	}
}
