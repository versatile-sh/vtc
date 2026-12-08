package gitrepo

import "errors"

var errBadPattern = errors.New("the pattern is malformed")

type globber struct {
	pattern  string
	pathname bool
}

func globMatch(pattern, text string, pathname bool) (bool, error) {
	return globber{pattern, pathname}.match(0, text)
}

func (g globber) match(p int, text string) (bool, error) {
	pat := g.pattern
	t := 0
	for p < len(pat) {
		c := pat[p]
		switch c {
		case '\\':
			if p+1 >= len(pat) {
				return false, errBadPattern
			}
			if t >= len(text) || text[t] != pat[p+1] {
				return false, nil
			}
			p, t = p+2, t+1
		case '?':
			if t >= len(text) || (g.pathname && text[t] == '/') {
				return false, nil
			}
			p, t = p+1, t+1
		case '[':
			if t >= len(text) {
				_, _, err := bracket(pat, p, 0)
				return false, err
			}
			ok, next, err := bracket(pat, p, text[t])
			if err != nil {
				return false, err
			}
			if !ok || (g.pathname && text[t] == '/') {
				return false, nil
			}
			p, t = next, t+1
		case '*':
			return g.star(p, text[t:])
		default:
			if t >= len(text) || text[t] != c {
				return false, nil
			}
			p, t = p+1, t+1
		}
	}
	return t == len(text), nil
}

func (g globber) star(p int, text string) (bool, error) {
	pat := g.pattern
	start := p
	for p < len(pat) && pat[p] == '*' {
		p++
	}
	crossSlash := !g.pathname
	if g.pathname && p-start >= 2 {
		before := start == 0 || pat[start-1] == '/'
		after := p == len(pat) || pat[p] == '/' || (pat[p] == '\\' && p+1 < len(pat) && pat[p+1] == '/')
		if before && after {
			if p < len(pat) && pat[p] == '/' {
				ok, err := g.match(p+1, text)
				if ok || err != nil {
					return ok, err
				}
			}
			crossSlash = true
		}
	}
	if p == len(pat) {
		for i := 0; i < len(text); i++ {
			if text[i] == '/' && !crossSlash {
				return false, nil
			}
		}
		return true, nil
	}
	for i := 0; i <= len(text); i++ {
		ok, err := g.match(p, text[i:])
		if ok || err != nil {
			return ok, err
		}
		if i < len(text) && text[i] == '/' && !crossSlash {
			return false, nil
		}
	}
	return false, nil
}

func bracket(pat string, p int, c byte) (matched bool, next int, err error) {
	p++
	negate := false
	if p < len(pat) && (pat[p] == '!' || pat[p] == '^') {
		negate = true
		p++
	}
	first := true
	for {
		if p >= len(pat) {
			return false, 0, errBadPattern
		}
		ch := pat[p]
		if ch == ']' && !first {
			return matched != negate, p + 1, nil
		}
		first = false
		if ch == '[' && p+1 < len(pat) && pat[p+1] == ':' {
			end := classEnd(pat, p+2)
			if end < 0 {
				return false, 0, errBadPattern
			}
			in, ok := inClass(pat[p+2:end], c)
			if !ok {
				return false, 0, errBadPattern
			}
			matched = matched || in
			p = end + 2
			continue
		}
		lo, n, err := bracketChar(pat, p)
		if err != nil {
			return false, 0, err
		}
		p += n
		if p+1 < len(pat) && pat[p] == '-' && pat[p+1] != ']' {
			hi, m, err := bracketChar(pat, p+1)
			if err != nil {
				return false, 0, err
			}
			p += 1 + m
			matched = matched || (lo <= c && c <= hi)
			continue
		}
		matched = matched || c == lo
	}
}

func bracketChar(pat string, p int) (byte, int, error) {
	if pat[p] == '\\' {
		if p+1 >= len(pat) {
			return 0, 0, errBadPattern
		}
		return pat[p+1], 2, nil
	}
	return pat[p], 1, nil
}

func classEnd(pat string, from int) int {
	for i := from; i+1 < len(pat); i++ {
		if pat[i] == ':' && pat[i+1] == ']' {
			return i
		}
		if pat[i] == ']' {
			return -1
		}
	}
	return -1
}

func inClass(name string, c byte) (in, known bool) {
	lower, upper, digit := c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9'
	switch name {
	case "alnum":
		return lower || upper || digit, true
	case "alpha":
		return lower || upper, true
	case "blank":
		return c == ' ' || c == '\t', true
	case "cntrl":
		return c < 0x20 || c == 0x7f, true
	case "digit":
		return digit, true
	case "graph":
		return c > 0x20 && c < 0x7f, true
	case "lower":
		return lower, true
	case "print":
		return c >= 0x20 && c < 0x7f, true
	case "punct":
		return c > 0x20 && c < 0x7f && !lower && !upper && !digit, true
	case "space":
		return c == ' ' || (c >= '\t' && c <= '\r'), true
	case "upper":
		return upper, true
	case "xdigit":
		return digit || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'), true
	}
	return false, false
}
