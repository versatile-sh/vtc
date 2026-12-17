package playwright

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/jsgraph"
)

var (
	byPath     = regexp.MustCompile(`\b(?:setInputFiles|setFiles|addInitScript|addScriptTag|addStyleTag|routeFromHAR|launchPersistentContext|launch)\s*\(|(?:^|[^$\w.])eval\s*\(|\bprocess\.binding\b|\bnew\s+Function\b|\b_?electron\b`)
	quietNode  = []string{"assert", "async_hooks", "buffer", "constants", "crypto", "diagnostics_channel", "dns", "events", "http", "http2", "https", "net", "os", "path", "perf_hooks", "process", "punycode", "querystring", "stream", "string_decoder", "timers", "tls", "tty", "url", "util", "zlib"}
	runnerPkgs = []string{"@playwright/test", "playwright", "playwright-core"}
)

func (l Listing) otherUsers(g *jsgraph.Graph, dir string, helpers, changed, specs []string) string {
	if user := g.OtherUser(changed, specs); user != "" {
		return fmt.Sprintf("%s uses a changed file and no spec imports it", user)
	}
	if len(helpers) == 0 {
		return ""
	}
	config, ok := g.GlobalText()
	if !ok {
		return "the config cannot be read"
	}
	for _, h := range helpers {
		if base := filepath.Base(h); strings.Contains(config, base) || strings.Contains(config, strings.TrimSuffix(base, filepath.Ext(base))) {
			return fmt.Sprintf("the config names %s", base)
		}
	}
	if l.serverOutside(dir) {
		return "the web server runs outside the folder of the suite, so its files are not known"
	}
	return ""
}

func (l Listing) serverOutside(dir string) bool {
	text := strings.Join(l.reach.server.commands, "\n")
	for _, cwd := range l.reach.server.cwds {
		if !inside(dir, cwd) {
			return true
		}
	}
	if len(l.reach.server.commands) > 0 {
		if raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, "package.json"))); err == nil {
			text += string(raw)
		}
	}
	return strings.Contains(text, "..")
}

func wideReader(g *jsgraph.Graph, spec string) string {
	outside, byName := g.Beyond(spec, byPath.MatchString)
	for _, o := range outside {
		kind, name, _ := strings.Cut(o, ":")
		if kind == "node" && slices.Contains(quietNode, strings.SplitN(name, "/", 2)[0]) || kind == "pkg" && slices.Contains(runnerPkgs, name) {
			continue
		}
		return "it can read files by other means than imports (" + o + ")"
	}
	if byName {
		return "it gives Playwright files by path, or runs text as code"
	}
	return ""
}
