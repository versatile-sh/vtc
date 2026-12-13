package playwright

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
)

// Sources reads a spec file by the path the JSON reporter reports, relative to the Playwright root directory.
type Sources func(file string) ([]byte, error)

// WithSources returns t that reads spec files through read, to find serial groups.
func (t *Tests) WithSources(read Sources) *Tests {
	return &Tests{run: t.run, read: read}
}

type source struct {
	code, text []byte
	starts     []int
	ok         bool
}

func (t *Tests) serialGroups(items []parsed, root string) ([]string, []string) {
	read := t.read
	if read == nil {
		read = func(file string) ([]byte, error) {
			return os.ReadFile(filepath.Clean(filepath.Join(root, filepath.FromSlash(file))))
		}
	}
	cache := map[string]*source{}
	unreadable := map[string]bool{}
	groups := make([]string, len(items))
	for i, item := range items {
		file := item.test.File
		src, seen := cache[file]
		if !seen {
			raw, err := read(file)
			if err == nil {
				src = scan(raw)
			}
			if err != nil || !src.ok {
				src = &source{}
				unreadable[file] = true
			}
			cache[file] = src
		}
		fileKey := item.test.Project + "\x00" + file
		switch {
		case !src.ok:
			groups[i] = fileKey
		case src.fileSerial():
			groups[i] = fileKey
		default:
			for _, d := range item.describes {
				if src.describeSerial(d.line, d.column) {
					groups[i] = fmt.Sprintf("%s\x00%d:%d", fileKey, d.line, d.column)
					break
				}
			}
		}
	}
	var notes []string
	for file := range unreadable {
		notes = append(notes, fmt.Sprintf("%s could not be read to find serial groups, so its tests stay together on one shard", file))
	}
	slices.Sort(notes)
	return groups, notes
}

func scan(raw []byte) *source {
	n := len(raw)
	code := make([]byte, n)
	text := make([]byte, n)
	copy(code, raw)
	copy(text, raw)
	blank := func(b []byte, from, to int) {
		for k := from; k < to; k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	i := 0
	for i < n {
		c := raw[i]
		switch {
		case c == '/' && i+1 < n && raw[i+1] == '/':
			j := i
			for j < n && raw[j] != '\n' {
				j++
			}
			blank(code, i, j)
			blank(text, i, j)
			i = j
		case c == '/' && i+1 < n && raw[i+1] == '*':
			j := i + 2
			for j+1 < n && !(raw[j] == '*' && raw[j+1] == '/') {
				j++
			}
			j = min(j+2, n)
			blank(code, i, j)
			blank(text, i, j)
			i = j
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for j < n && raw[j] != c {
				if raw[j] == '\\' {
					j++
				}
				if c != '`' && j < n && raw[j] == '\n' {
					break
				}
				j++
			}
			j = min(j+1, n)
			blank(code, i+1, max(i+1, j-1))
			i = j
		default:
			i++
		}
	}
	s := &source{code: code, text: text, starts: []int{0}}
	for k, b := range raw {
		if b == '\n' {
			s.starts = append(s.starts, k+1)
		}
	}
	depth := 0
	for _, b := range code {
		switch b {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
		}
		if depth < 0 {
			return &source{}
		}
	}
	s.ok = depth == 0
	return s
}

var serialMode = regexp.MustCompile(`mode\s*:\s*['"]serial['"]`)

func (s *source) fileSerial() bool {
	return s.configures(0, len(s.code), 0)
}

func (s *source) configures(from, to, wantDepth int) bool {
	depth := 0
	for i := from; i < to; i++ {
		switch s.code[i] {
		case '{':
			depth++
		case '}':
			depth--
		case '.':
			if depth == wantDepth && strings.HasPrefix(string(s.code[i:min(to, i+11)]), ".configure(") {
				open := i + len(".configure")
				if end := s.closing(open); end > 0 && serialMode.Match(s.text[open:end]) {
					return true
				}
			}
		}
	}
	return false
}

func (s *source) closing(open int) int {
	depth := 0
	for i := open; i < len(s.code); i++ {
		switch s.code[i] {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func (s *source) describeSerial(line, column int) bool {
	if line < 1 || line > len(s.starts) {
		return false
	}
	start := s.starts[line-1]
	end := len(s.code)
	if line < len(s.starts) {
		end = s.starts[line]
	}
	at := start + byteOffset(s.code[start:end], column-1)
	paren := -1
	for i := at; i < len(s.code); i++ {
		if s.code[i] == '(' {
			paren = i
			break
		}
	}
	if paren < 0 {
		return false
	}
	callee := s.code[:paren]
	k := len(callee)
	for k > 0 && (isIdent(callee[k-1]) || callee[k-1] == '.') {
		k--
	}
	parts := strings.Split(string(callee[k:]), ".")
	for i, p := range parts {
		if p == "serial" && i > 0 && parts[i-1] == "describe" {
			return true
		}
	}
	closeAt := s.closing(paren)
	if closeAt < 0 {
		return false
	}
	return s.configures(paren, closeAt, 1)
}

func isIdent(b byte) bool {
	return b == '_' || b == '$' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func byteOffset(line []byte, units int) int {
	off := 0
	for off < len(line) && units > 0 {
		r := []rune(string(line[off:min(off+4, len(line))]))[0]
		size := len(string(r))
		if r == 0xFFFD {
			size = 1
		}
		units -= len(utf16.Encode([]rune{r}))
		off += size
	}
	return off
}
