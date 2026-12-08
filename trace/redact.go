package trace

import (
	"net/url"
	"strconv"
	"strings"
)

const hidden = "[redacted]"

var secretWords = []string{"token", "secret", "password", "passwd", "pwd", "key", "auth", "cred", "cookie", "session", "signature"}

var userFlags = map[string]bool{"u": true, "user": true, "proxy-user": true, "U": true}

var headerFlags = map[string]bool{"H": true, "header": true, "proxy-header": true}

// Redact returns args safe to write: a shell script becomes its size; key=value, header, user and secret-named flag
// values are hidden; URL user info is removed.
func Redact(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		switch {
		case i == 2 && scriptFlag(args[1]):
			out[i] = "<script " + strconv.Itoa(len(a)) + " bytes>"
		case i > 0 && valueOf(args[i-1]) == "header" && !strings.HasPrefix(a, "-"):
			out[i] = redactHeader(a)
		case i > 0 && valueOf(args[i-1]) == "hidden" && !strings.HasPrefix(a, "-"):
			out[i] = hidden
		case i > 0 && valueOf(args[i-1]) == "user" && strings.Contains(a, ":"):
			out[i] = hidden
		default:
			out[i] = redactWord(a)
		}
	}
	return out
}

func valueOf(flag string) string {
	name, _, hasValue := strings.Cut(flag, "=")
	trimmed := strings.TrimLeft(name, "-")
	switch {
	case hasValue || trimmed == name:
		return ""
	case headerFlags[trimmed]:
		return "header"
	case userFlags[trimmed]:
		return "user"
	case secretName(trimmed):
		return "hidden"
	}
	return ""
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
	if len(a) > 2 && a[0] == '-' && a[1] != '-' && (headerFlags[a[1:2]] || userFlags[a[1:2]]) && strings.Contains(a, ":") && !strings.Contains(a, "=") {
		return a[:2] + hidden
	}
	if name, _, ok := strings.Cut(a, "="); ok {
		trimmed := strings.TrimLeft(name, "-")
		switch {
		case trimmed != name && headerFlags[trimmed]:
			return name + "=" + redactHeader(a[len(name)+1:])
		case trimmed != name && userFlags[trimmed] && !strings.Contains(a[len(name)+1:], ":"):
			return a
		case trimmed != name && !userFlags[trimmed] && !secretName(trimmed):
			return name + "=" + redactURL(a[len(name)+1:])
		case trimmed == name && !configKey(name):
			return redactURL(a)
		}
		return name + "=" + hidden
	}
	if name, _, ok := strings.Cut(a, ":"); ok && secretName(name) && configKey(name) {
		return name + ": " + hidden
	}
	return redactURL(a)
}

func redactHeader(a string) string {
	if name, _, ok := strings.Cut(a, ":"); ok && configKey(strings.TrimSpace(name)) {
		return strings.TrimSpace(name) + ": " + hidden
	}
	return hidden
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

func configKey(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	for _, r := range s {
		ok := r == '_' || r == '.' || r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func shellWords(s string) ([]string, bool) {
	var words []string
	var cur strings.Builder
	in, quote, escaped := false, rune(0), false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped, in = false, true
		case quote != 0 && r == quote:
			quote = 0
		case quote == '\'':
			cur.WriteRune(r)
		case r == '\\':
			escaped, in = true, true
		case quote != 0:
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 || escaped {
		return nil, false
	}
	if in {
		words = append(words, cur.String())
	}
	return words, true
}

func program(script string) string {
	words, ok := shellWords(script)
	if !ok {
		return ""
	}
	for _, w := range words {
		if n, _, isAssign := strings.Cut(w, "="); isAssign && configKey(n) {
			continue
		}
		for _, r := range w {
			safe := r == '_' || r == '.' || r == '-' || r == '/' || r == '+' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
			if !safe {
				return ""
			}
		}
		return w
	}
	return ""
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
