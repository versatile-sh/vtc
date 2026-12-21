package spec

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

type glob struct {
	raw    string
	neg    bool
	hidden bool
	base   bool
	re     []*regexp.Regexp
}

func compileAll(patterns []string) ([]glob, error) {
	out := make([]glob, 0, len(patterns))
	for _, p := range patterns {
		body, neg := strings.CutPrefix(strings.TrimSpace(p), "!")
		g, err := compile(body)
		if err != nil {
			return nil, err
		}
		g.neg, g.hidden = neg, true
		out = append(out, g)
	}
	if len(out) > 0 && out[0].neg {
		return nil, refuse(fmt.Sprintf("files that start with the exclusion %q", patterns[0]), "put a glob that selects specs before it")
	}
	return out, nil
}

func compile(pattern string) (glob, error) {
	body := strings.TrimPrefix(pattern, "./")
	if strings.HasSuffix(body, "/") {
		body += "**"
	}
	if body == "" || strings.HasPrefix(body, "/") {
		return glob{}, refuse(fmt.Sprintf("the pattern %q is empty or absolute", pattern), "write it relative to the folder of the step")
	}
	all, err := expandBraces(body)
	if err != nil {
		return glob{}, err
	}
	g := glob{raw: pattern, base: !strings.Contains(body, "/")}
	for _, one := range all {
		text, err := translate(one)
		if err != nil {
			return glob{}, refuse(fmt.Sprintf("the pattern %q: %v", pattern, err), "write it with *, ?, **, [ab], {a,b} and @(a|b)")
		}
		re, err := regexp.Compile(`^(?s:` + text + `)$`)
		if err != nil {
			return glob{}, refuse(fmt.Sprintf("the pattern %q: %v", pattern, err), "close its brackets")
		}
		g.re = append(g.re, re)
	}
	return g, nil
}

const maxAlternatives = 4096

func expandBraces(s string) ([]string, error) {
	open, depth := -1, 0
	var cuts []int
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case c == '{':
			if depth == 0 {
				open, cuts = i, nil
			}
			depth++
		case c == ',' && depth == 1:
			cuts = append(cuts, i)
		case c == '}' && depth > 0:
			if depth--; depth > 0 {
				continue
			}
			if strings.Contains(s[open:i], "..") {
				return nil, refuse(fmt.Sprintf("the pattern %q holds a range", s), "write the alternatives out: {1,2,3}")
			}
			return expandAt(s, open, i, cuts)
		}
	}
	if depth > 0 {
		return nil, refuse(fmt.Sprintf("the pattern %q has an open brace", s), "close it with }")
	}
	return []string{s}, nil
}

func expandAt(s string, open, end int, cuts []int) ([]string, error) {
	var out []string
	from := open + 1
	for _, to := range append(cuts, end) {
		more, err := expandBraces(s[:open] + s[from:to] + s[end+1:])
		if err != nil {
			return nil, err
		}
		if out = append(out, more...); len(out) > maxAlternatives {
			return nil, refuse(fmt.Sprintf("the pattern %q has over %d alternatives", s, maxAlternatives), "write fewer braces")
		}
		from = to + 1
	}
	return out, nil
}

func translate(s string) (string, error) {
	var b strings.Builder
	var groups []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i+1 < len(s) && s[i+1] == '(' && strings.IndexByte("@?*+!", c) >= 0 {
			if c == '!' {
				return "", errors.New("!( ) cannot be evaluated")
			}
			groups = append(groups, c)
			b.WriteString("(?:")
			i++
			continue
		}
		switch c {
		case '*':
			i += writeStars(&b, s, i)
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := classEnd(s, i)
			if end < 0 {
				return "", errors.New("open bracket")
			}
			b.WriteString(class(s[i+1 : end]))
			i = end
		case '\\':
			if i++; i == len(s) {
				return "", errors.New("ends in a backslash")
			}
			b.WriteString(regexp.QuoteMeta(s[i : i+1]))
		case '|':
			if len(groups) > 0 {
				b.WriteByte('|')
			} else {
				b.WriteString(`\|`)
			}
		case ')':
			if len(groups) == 0 {
				b.WriteString(`\)`)
				continue
			}
			b.WriteByte(')')
			if last := groups[len(groups)-1]; last != '@' {
				b.WriteByte(last)
			}
			groups = groups[:len(groups)-1]
		default:
			if c < 0x80 {
				b.WriteString(regexp.QuoteMeta(s[i : i+1]))
			} else {
				b.WriteByte(c)
			}
		}
	}
	if len(groups) > 0 {
		return "", errors.New("open parenthesis")
	}
	return b.String(), nil
}

func writeStars(b *strings.Builder, s string, i int) int {
	n := 1
	for i+n < len(s) && s[i+n] == '*' {
		n++
	}
	whole := n == 2 && (i == 0 || s[i-1] == '/')
	switch {
	case whole && i+n < len(s) && s[i+n] == '/':
		b.WriteString("(?:[^/]+/)*")
		return n
	case whole && i+n == len(s):
		b.WriteString(".*")
	default:
		b.WriteString("[^/]*")
	}
	return n - 1
}

func classEnd(s string, i int) int {
	from := i + 1
	if from < len(s) && (s[from] == '!' || s[from] == '^') {
		from++
	}
	if from >= len(s) {
		return -1
	}
	if at := strings.IndexByte(s[from+1:], ']'); at >= 0 {
		return from + 1 + at
	}
	return -1
}

func class(body string) string {
	neg := ""
	if body[0] == '!' || body[0] == '^' {
		neg, body = "^", body[1:]
	}
	return "[" + neg + strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `^`, `\^`).Replace(body) + "]"
}

func (g glob) match(file string) bool {
	if !g.hidden && hiddenPart(file) && !hiddenPart(g.raw) {
		return false
	}
	for _, re := range g.re {
		if re.MatchString(file) {
			return true
		}
	}
	return false
}

func (g glob) excludes(file string) bool {
	if g.base {
		file = path.Base(file)
	}
	return g.match(file)
}

func hiddenPart(p string) bool {
	return strings.HasPrefix(p, ".") || strings.Contains(p, "/.")
}

func selects(globs []glob, file string) bool {
	in := false
	for _, g := range globs {
		if g.match(file) {
			in = !g.neg
		}
	}
	return in
}
