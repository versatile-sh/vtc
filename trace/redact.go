package trace

import (
	"net/url"
	"strconv"
	"strings"
)

const hidden = "[redacted]"

var secretWords = []string{"token", "secret", "password", "passwd", "pwd", "key", "auth", "cred", "cookie", "session", "signature"}

// Redact returns args safe to write: a shell script becomes its size, NAME=value and secret-named flag values are
// hidden, and URL user info is removed.
func Redact(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if i == 2 && scriptFlag(args[1]) {
			out[i] = "<script " + strconv.Itoa(len(a)) + " bytes>"
			continue
		}
		if i > 0 && secretFlag(args[i-1]) && !strings.HasPrefix(a, "-") {
			out[i] = hidden
			continue
		}
		out[i] = redactWord(a)
	}
	return out
}

func scriptFlag(a string) bool {
	if len(a) < 2 || len(a) > 5 || a[0] != '-' || a[len(a)-1] != 'c' {
		return false
	}
	for _, r := range a[1:] {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

func redactWord(a string) string {
	if name, _, ok := strings.Cut(a, "="); ok {
		trimmed := strings.TrimLeft(name, "-")
		if trimmed != name && !secretName(trimmed) {
			return name + "=" + redactURL(a[len(name)+1:])
		}
		if trimmed == name && !isIdentifier(name) {
			return redactURL(a)
		}
		return name + "=" + hidden
	}
	return redactURL(a)
}

func secretFlag(a string) bool {
	name, _, hasValue := strings.Cut(a, "=")
	trimmed := strings.TrimLeft(name, "-")
	return !hasValue && trimmed != name && secretName(trimmed)
}

func secretName(name string) bool {
	lower := strings.ToLower(name)
	for _, w := range secretWords {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		ok := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func redactURL(s string) string {
	i := strings.Index(s, "://")
	if i < 0 || !strings.Contains(s[i+3:], "@") {
		return s
	}
	u, err := url.Parse(s)
	if err != nil || u.User == nil {
		end := strings.IndexAny(s[i+3:], "/?#")
		at := strings.LastIndex(s[i+3:], "@")
		if end >= 0 && at > end {
			return s
		}
		return s[:i+3] + hidden + "@" + s[i+3+at+1:]
	}
	u.User = nil
	return strings.Replace(u.String(), "://", "://"+hidden+"@", 1)
}
