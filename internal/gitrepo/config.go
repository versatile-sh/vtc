package gitrepo

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type settings struct {
	objectFormat string
	excludesFile string
	bare         string
}

var coreKeys = map[string]bool{
	"repositoryformatversion": true, "filemode": true, "bare": true, "logallrefupdates": true, "ignorecase": true,
	"symlinks": true, "autocrlf": true, "safecrlf": true, "fsmonitor": true, "untrackedcache": true, "editor": true,
	"pager": true, "excludesfile": true, "hookspath": true, "sshcommand": true, "askpass": true, "quotepath": true,
	"commentchar": true, "commentstring": true, "whitespace": true, "precomposeunicode": true, "compression": true,
	"loosecompression": true,
}

var gitEnvAllowed = []string{
	"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_AUTHOR_DATE", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL",
	"GIT_COMMITTER_DATE", "GIT_EDITOR", "GIT_SEQUENCE_EDITOR", "GIT_PAGER", "GIT_TERMINAL_PROMPT", "GIT_ASKPASS",
	"GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSH_VARIANT", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM",
	"GIT_SSL_CAINFO", "GIT_SSL_CAPATH", "GIT_SSL_CERT", "GIT_SSL_KEY", "GIT_SSL_NO_VERIFY", "GIT_SSL_VERSION", "GIT_SSL_CIPHER_LIST",
	"GIT_PROXY_SSL_CAINFO", "GIT_PROXY_SSL_CERT", "GIT_PROXY_SSL_KEY", "GIT_HTTP_USER_AGENT", "GIT_HTTP_LOW_SPEED_LIMIT",
	"GIT_HTTP_LOW_SPEED_TIME", "GIT_ALLOW_PROTOCOL", "GIT_PROTOCOL", "GIT_PROTOCOL_FROM_USER", "GIT_MERGE_AUTOEDIT", "GIT_OPTIONAL_LOCKS",
}

type environ []string

func (e environ) lookup(name string) (string, bool) {
	for i := len(e) - 1; i >= 0; i-- {
		if k, v, _ := strings.Cut(e[i], "="); k == name {
			return v, true
		}
	}
	return "", false
}

func (e environ) get(name string) string {
	v, _ := e.lookup(name)
	return v
}

func checkEnv(environ environ) error {
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "GIT_") && !contains(gitEnvAllowed, name) {
			return fallback("the variable %s may change what git reads", name)
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func configFiles(common string, env environ) []string {
	var files []string
	if env.get("GIT_CONFIG_NOSYSTEM") == "" {
		files = append(files, cmpOr(env.get("GIT_CONFIG_SYSTEM"), "/etc/gitconfig"))
	}
	if g, ok := env.lookup("GIT_CONFIG_GLOBAL"); ok {
		files = append(files, g)
	} else {
		if x := xdgConfig("config", env); x != "" {
			files = append(files, x)
		}
		if home := env.get("HOME"); home != "" {
			files = append(files, filepath.Join(home, ".gitconfig"))
		}
	}
	return append(files, filepath.Join(common, "config"))
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func xdgConfig(name string, env environ) string {
	if x := env.get("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "git", name)
	}
	if home := env.get("HOME"); home != "" {
		return filepath.Join(home, ".config", "git", name)
	}
	return ""
}

func loadSettings(common string, env environ) (settings, error) {
	s := settings{objectFormat: "sha1"}
	for _, file := range configFiles(common, env) {
		if file == "" || file == os.DevNull {
			continue
		}
		data, err := readFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return s, fallback("the config %s cannot be read", file)
		}
		if err := s.parse(string(data)); err != nil {
			return s, err
		}
	}
	if s.bare != "" && s.bare != "false" {
		return s, fallback("core.bare is %q", s.bare)
	}
	return s, nil
}

func (s *settings) parse(text string) error {
	section := ""
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				return fallback("a config section header cannot be parsed")
			}
			rest := strings.TrimSpace(line[end+1:])
			if rest != "" && rest[0] != '#' && rest[0] != ';' {
				return fallback("a config line holds a section and a key")
			}
			head := line[1:end]
			name, _, _ := strings.Cut(head, " ")
			name, _, _ = strings.Cut(name, ".")
			section = strings.ToLower(strings.TrimSpace(name))
			switch section {
			case "include", "includeif", "index", "feature":
				return fallback("the config has a [%s] section", section)
			}
			continue
		}
		key, value, hasValue := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if strings.HasSuffix(strings.TrimSpace(raw), "\\") {
			return fallback("a config value continues on the next line")
		}
		v, err := configValue(value, hasValue)
		if err != nil {
			return err
		}
		switch section {
		case "core":
			if !coreKeys[key] {
				return fallback("core.%s is set", key)
			}
			switch key {
			case "excludesfile":
				s.excludesFile = v
			case "bare":
				s.bare = strings.ToLower(v)
			case "autocrlf":
				if lv := strings.ToLower(v); lv != "false" && lv != "input" && lv != "no" && lv != "off" && lv != "0" {
					return fallback("core.autocrlf is %q", v)
				}
			case "repositoryformatversion":
				if v != "0" && v != "1" {
					return fallback("core.repositoryformatversion is %q", v)
				}
			}
		case "extensions":
			if key != "objectformat" {
				return fallback("extensions.%s is set", key)
			}
			s.objectFormat = strings.ToLower(v)
		}
	}
	return nil
}

func configValue(raw string, has bool) (string, error) {
	if !has {
		return "true", nil
	}
	var b strings.Builder
	quoted := false
	raw = strings.TrimSpace(raw)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '"':
			quoted = !quoted
		case c == '\\':
			i++
			if i >= len(raw) {
				return "", fallback("a config value ends in a backslash")
			}
			switch raw[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case '"', '\\':
				b.WriteByte(raw[i])
			default:
				return "", fallback("a config value has an unknown escape")
			}
		case !quoted && (c == '#' || c == ';'):
			return strings.TrimSpace(b.String()), nil
		default:
			b.WriteByte(c)
		}
	}
	if quoted {
		return "", fallback("a config value has an open quote")
	}
	return strings.TrimSpace(b.String()), nil
}
