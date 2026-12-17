package playwright

import (
	"context"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	textURL      = regexp.MustCompile("\\b(?:https?|wss?)://([^/'\"\\s`$\\\\)?#]*)")
	outsideFiles = regexp.MustCompile("\\b(?:tmpdir|homedir)\\s*\\(|['\"`]/(?:tmp|home|root|etc|var|usr|opt|mnt|srv|data)/|\\bprocess\\.env\\.(?:HOME|TMPDIR|TEMP|TMP|USERPROFILE)\\b")
	reaches      = regexp.MustCompile(`\b(?:page|context|browser|request|fetch|newPage|newContext|WebSocket|EventSource|XMLHttpRequest|connect|connectOverCDP)\b`)
	standardURLs = []string{"www.w3.org", "schema.org", "json-schema.org"}
	keyedNode    = append([]string{"fs"}, slices.DeleteFunc(slices.Clone(quietNode), func(m string) bool {
		return slices.Contains([]string{"dns", "http", "http2", "https", "net", "tls"}, m)
	})...)
	keyedPkgs = append([]string{"@axe-core/playwright", "@faker-js/faker", "date-fns", "dayjs", "dotenv", "js-yaml", "lodash", "lodash-es", "luxon", "nanoid", "uuid", "yaml", "zod"}, runnerPkgs...)
)

// ForeignServer names a server the tests use that this run does not start: one on another machine, or one that already answers on this one; ""
// when every origin is free on this machine. What such a server answers is in no key.
func ForeignServer(ctx context.Context, origins []string) string {
	for _, o := range origins {
		u, err := url.Parse(o)
		if err != nil || !loopback(u.Hostname()) {
			return "the tests use " + o + ", a server this run does not start"
		}
		port := u.Port()
		if port == "" {
			port = map[string]string{"https": "443"}[u.Scheme]
		}
		if port == "" {
			port = "80"
		}
		for _, host := range []string{"127.0.0.1", "::1"} {
			if c, err := (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(ctx, "tcp", net.JoinHostPort(host, port)); err == nil {
				_ = c.Close()
				return "a server vtc did not start already answers at " + o
			}
		}
	}
	return ""
}

// IsScript reports whether a file is JavaScript or TypeScript by its name.
func IsScript(file string) bool {
	return slices.Contains(scriptExts, strings.ToLower(filepath.Ext(file)))
}

// Reaches names what in the texts of a spec and its imports may ask a server: a page, a request or a connection. No reading tells which address it
// asks in the end, so without the project's promise about its server such a spec has no key.
func Reaches(texts []string) string {
	for _, text := range texts {
		if word := reaches.FindString(withoutComments(text)); word != "" {
			return word
		}
	}
	return ""
}

func loopback(host string) bool {
	host = strings.ToLower(host)
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// Unchecked says why no key can hold all a spec depends on, by the texts of the spec and its imports, what they take from outside the project
// and the origins of the config: a program, a package or a server it may ask, or files outside the checkout; "" when nothing of it shows.
func Unchecked(texts, outside, origins []string) string {
	for _, o := range outside {
		kind, name, _ := strings.Cut(o, ":")
		name = strings.TrimSuffix(name, "/promises")
		if kind == "node" && slices.Contains(keyedNode, strings.SplitN(name, "/", 2)[0]) || kind == "pkg" && slices.Contains(keyedPkgs, name) {
			continue
		}
		return "it uses " + name
	}
	for _, text := range texts {
		text = withoutComments(text)
		if outsideFiles.MatchString(text) {
			return "it names files outside the checkout"
		}
		for _, m := range textURL.FindAllStringSubmatch(text, -1) {
			host, port, _ := strings.Cut(m[1], ":")
			known := port == "" || slices.ContainsFunc(origins, func(o string) bool { return strings.HasSuffix(o, ":"+port) })
			if m[1] != "" && !slices.Contains(standardURLs, host) && !(loopback(host) && known) {
				return "it names the server " + m[1]
			}
		}
	}
	return ""
}
