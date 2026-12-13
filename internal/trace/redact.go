package trace

import (
	"net/url"
	"strconv"
	"strings"
)

const hidden = "[redacted]"

var secretWords = []string{"token", "secret", "pass", "pwd", "key", "auth", "cred", "cookie", "session", "signature"}

var flagKinds = map[string]string{
	"H": "header", "header": "header", "proxy-header": "header",
	"u": "user", "user": "user", "proxy-user": "user", "U": "user",
	"d": "data", "data": "data", "data-raw": "data", "data-binary": "data", "data-ascii": "data", "data-urlencode": "data",
	"json": "data", "F": "data", "form": "data", "form-string": "data",
}

// Redact returns args safe to write: a shell or cmd script becomes its size; key=value, header, user, body and
// secret-named flag values, URL user info and secret query parameters are hidden.
func Redact(args []string) []string {
	out := make([]string, len(args))
	at, whole := scriptAt(args)
	for i, a := range args {
		kind := ""
		if i > 0 {
			kind = flagKind(args[i-1])
		}
		dash := strings.HasPrefix(a, "-")
		switch {
		case at > 0 && (i == at || whole && i > at):
			out[i] = "<script " + strconv.Itoa(len(a)) + " bytes>"
		case kind == "secret", kind == "data" && !dash, kind == "user" && strings.Contains(a, ":"):
			out[i] = hidden
		case kind == "header" && !dash:
			out[i] = redactHeader(a)
		default:
			out[i] = redactWord(a)
		}
	}
	return out
}

func scriptAt(args []string) (int, bool) {
	if len(args) < 3 {
		return 0, false
	}
	if !strings.EqualFold(progName(args[0]), "cmd") {
		if scriptFlag(args[1]) {
			return 2, false
		}
		return 0, false
	}
	for i := 1; i < len(args)-1 && strings.HasPrefix(args[i], "/"); i++ {
		if f := strings.ToLower(args[i]); f == "/c" || f == "/k" {
			return i + 1, true
		}
	}
	return 0, false
}

func progName(path string) string {
	name := path[strings.LastIndexAny(path, `/\`)+1:]
	if len(name) > 4 && strings.EqualFold(name[len(name)-4:], ".exe") {
		return name[:len(name)-4]
	}
	return name
}

func flagKind(flag string) string {
	name, _, hasValue := strings.Cut(flag, "=")
	trimmed := strings.TrimLeft(name, "-")
	switch {
	case hasValue || trimmed == name || trimmed == "":
		return ""
	case flagKinds[trimmed] != "":
		return flagKinds[trimmed]
	case secretName(trimmed):
		return "secret"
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
	if attached(a) {
		return a[:2] + hidden
	}
	if name, value, ok := strings.Cut(a, "="); ok {
		trimmed := strings.TrimLeft(name, "-")
		if trimmed == name {
			if configKey(name) {
				return name + "=" + hidden
			}
			return redactURL(a)
		}
		switch kind := flagKinds[trimmed]; {
		case kind == "header":
			return name + "=" + redactHeader(value)
		case kind == "user" && !strings.Contains(value, ":"):
			return a
		case kind == "data", kind == "user", secretName(trimmed):
			return name + "=" + hidden
		}
		return name + "=" + redactURL(value)
	}
	if name, _, ok := strings.Cut(a, ":"); ok && secretName(name) && configKey(name) {
		return name + ": " + hidden
	}
	return redactURL(a)
}

func attached(a string) bool {
	if len(a) < 3 || a[0] != '-' || a[1] == '-' {
		return false
	}
	rest := a[2:]
	switch flagKinds[a[1:2]] {
	case "header", "user":
		return strings.Contains(rest, ":")
	case "data":
		return strings.ContainsAny(rest[:1], "{[\"'@")
	}
	return a[1] == 'p' && !strings.Contains(rest, "=") && strings.Trim(rest, "abcdefghijklmnopqrstuvwxyz-") != ""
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

func cmdWords(s string) ([]string, bool) {
	var words []string
	var cur strings.Builder
	in, quoted, escaped := false, false, false
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped, in = false, true
		case r == '"':
			quoted, in = !quoted, true
		case quoted:
			cur.WriteRune(r)
		case r == '^':
			escaped, in = true, true
		case strings.ContainsRune("&|<>() \t\r\n", r):
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
			if !strings.ContainsRune(" \t\r\n", r) {
				words = append(words, string(r))
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quoted || escaped {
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
		return plainWord(w)
	}
	return ""
}

func cmdProgram(line string) string {
	words, ok := cmdWords(line)
	if !ok {
		return ""
	}
	setting, redirect := false, false
	for _, w := range words {
		switch {
		case w == "&" || w == "|" || w == "(" || w == ")":
			setting, redirect = false, false
		case w == "<" || w == ">":
			redirect = true
		case redirect:
			redirect = false
		case setting:
		case strings.EqualFold(strings.TrimPrefix(w, "@"), "set"):
			setting = true
		default:
			return plainWord(strings.TrimPrefix(w, "@"))
		}
	}
	return ""
}

func plainWord(w string) string {
	for _, r := range w {
		safe := r == '_' || r == '.' || r == '-' || r == '/' || r == '\\' || r == '+' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !safe {
			return ""
		}
	}
	return w
}

func redactURL(s string) string {
	i := strings.Index(s, "://")
	if i < 0 || !strings.ContainsAny(s[i+3:], "@?") {
		return s
	}
	u, err := url.Parse(s)
	if err != nil {
		rest := s[i+3:]
		if q := strings.IndexAny(rest, "?#"); q >= 0 {
			rest = rest[:q] + "?" + hidden
		}
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			rest = hidden + "@" + rest[at+1:]
		}
		return s[:i+3] + rest
	}
	user := u.User != nil
	u.User = nil
	u.RawQuery = redactQuery(u.RawQuery)
	out := u.String()
	if user {
		out = strings.Replace(out, "://", "://"+hidden+"@", 1)
	}
	return out
}

func redactQuery(q string) string {
	if q == "" {
		return q
	}
	parts := strings.Split(q, "&")
	for i, p := range parts {
		if k, _, ok := strings.Cut(p, "="); ok && (secretName(k) || strings.EqualFold(k, "sig")) {
			parts[i] = k + "=" + hidden
		}
	}
	return strings.Join(parts, "&")
}
