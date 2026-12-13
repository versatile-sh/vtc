package gitrepo

import (
	"bytes"
	"strings"
)

type rule struct {
	pattern   string
	negative  bool
	mustBeDir bool
	basename  bool
}

type ruleList struct {
	base  string
	rules []rule
}

func parseRules(data []byte, base string) ruleList {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	l := ruleList{base: base}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || line[0] == '#' {
			continue
		}
		line = trimUnescapedSpaces(line)
		r := rule{}
		if strings.HasPrefix(line, "!") {
			r.negative, line = true, line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.mustBeDir, line = true, line[:len(line)-1]
		}
		if line == "" {
			continue
		}
		r.basename = !strings.Contains(line, "/")
		r.pattern = strings.TrimPrefix(line, "/")
		l.rules = append(l.rules, r)
	}
	return l
}

func trimUnescapedSpaces(s string) string {
	end := len(s)
	lastSpace := -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ':
			if lastSpace < 0 {
				lastSpace = i
			}
		case '\\':
			i++
			if i >= len(s) {
				return s
			}
			lastSpace = -1
		default:
			lastSpace = -1
		}
	}
	if lastSpace >= 0 {
		end = lastSpace
	}
	return s[:end]
}

func (l ruleList) decide(p string, dir bool) (matched, excluded bool, err error) {
	name := p
	if l.base != "" {
		if !strings.HasPrefix(p, l.base) {
			return false, false, nil
		}
		name = p[len(l.base):]
	}
	base := p[strings.LastIndexByte(p, '/')+1:]
	for i := len(l.rules) - 1; i >= 0; i-- {
		r := l.rules[i]
		if r.mustBeDir && !dir {
			continue
		}
		var ok bool
		if r.basename {
			ok, err = globMatch(r.pattern, base, false)
		} else {
			ok, err = globMatch(r.pattern, name, true)
		}
		if err != nil {
			return false, false, err
		}
		if ok {
			return true, !r.negative, nil
		}
	}
	return false, false, nil
}

type excluder struct {
	dirs  map[string]ruleList
	files []ruleList
}

func (x *excluder) excluded(p string, dir bool) (bool, error) {
	for d := parentDir(p); ; d = parentDir(strings.TrimSuffix(d, "/")) {
		if l, ok := x.dirs[d]; ok {
			matched, ex, err := l.decide(p, dir)
			if err != nil || matched {
				return ex, err
			}
		}
		if d == "" {
			break
		}
	}
	for _, l := range x.files {
		matched, ex, err := l.decide(p, dir)
		if err != nil || matched {
			return ex, err
		}
	}
	return false, nil
}

func parentDir(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return ""
	}
	return p[:i+1]
}
