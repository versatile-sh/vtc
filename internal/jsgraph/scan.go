package jsgraph

import (
	"strings"
)

type refKind uint8

const (
	kindStatic refKind = iota
	kindDynamic
	kindRequire
	kindMock
	kindReference
	kindTypes
)

type ref struct {
	Spec string
	Kind refKind
}

type scanned struct {
	Refs   []ref
	Opaque string
}

type tokKind uint8

const (
	tokIdent tokKind = iota
	tokString
	tokTemplate
	tokPunct
	tokOther
)

type token struct {
	kind  tokKind
	text  string
	plain bool
}

var regexAfter = map[string]bool{
	"return": true, "typeof": true, "instanceof": true, "in": true, "of": true, "new": true,
	"delete": true, "void": true, "throw": true, "case": true, "do": true, "else": true,
	"yield": true, "await": true, "extends": true,
}

var jestMethods = map[string]bool{
	"mock": true, "unmock": true, "doMock": true, "dontMock": true, "setMock": true,
	"requireActual": true, "requireMock": true, "createMockFromModule": true, "genMockFromModule": true,
}

type lexer struct {
	src    string
	pos    int
	toks   []token
	braces []bool
	refs   []ref
	opaque string
}

func scan(src string) scanned {
	l := &lexer{src: strings.TrimPrefix(src, "\xef\xbb\xbf")}
	if strings.HasPrefix(l.src, "#!") {
		l.skipLine()
	}
	l.run()
	refs, opaque := match(l.toks)
	if l.opaque == "" {
		l.opaque = opaque
	}
	return scanned{Refs: append(l.refs, refs...), Opaque: l.opaque}
}

func (l *lexer) emit(k tokKind, text string, plain bool) {
	l.toks = append(l.toks, token{k, text, plain})
}

func (l *lexer) skipLine() {
	for l.pos < len(l.src) && l.src[l.pos] != '\n' {
		l.pos++
	}
}

func (l *lexer) run() {
	for l.pos < len(l.src) && l.opaque == "" {
		c := l.src[l.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			l.pos++
		case c == '/' && l.at(1) == '/':
			l.lineComment()
		case c == '/' && l.at(1) == '*':
			l.blockComment()
		case c == '/' && l.regexAllowed():
			l.regex()
		case c == '\'' || c == '"':
			l.quoted(c)
		case c == '`':
			l.pos++
			l.template()
		case c == '{':
			l.braces = append(l.braces, false)
			l.pos++
			l.emit(tokPunct, "{", false)
		case c == '}':
			l.closeBrace()
		case isIdentStart(c):
			l.ident()
		case c >= '0' && c <= '9':
			l.number()
		case c == '.' && strings.HasPrefix(l.src[l.pos:], "..."):
			l.pos += 3
			l.emit(tokPunct, "...", false)
		default:
			l.pos++
			l.emit(tokPunct, string(c), false)
		}
	}
}

func (l *lexer) at(off int) byte {
	if l.pos+off < len(l.src) {
		return l.src[l.pos+off]
	}
	return 0
}

func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || c == '#' || c >= 0x80 || (c|0x20 >= 'a' && c|0x20 <= 'z')
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func (l *lexer) ident() {
	start := l.pos
	for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
		l.pos++
	}
	l.emit(tokIdent, l.src[start:l.pos], false)
}

func (l *lexer) number() {
	for l.pos < len(l.src) && (isIdentPart(l.src[l.pos]) || l.src[l.pos] == '.') {
		l.pos++
	}
	l.emit(tokOther, "", false)
}

func (l *lexer) lineComment() {
	start := l.pos
	l.skipLine()
	text := l.src[start:l.pos]
	if strings.HasPrefix(text, "///") && strings.Contains(text, "<reference") {
		if p, ok := attr(text, "path"); ok {
			l.refs = append(l.refs, ref{p, kindReference})
		}
		if p, ok := attr(text, "types"); ok {
			l.refs = append(l.refs, ref{p, kindTypes})
		}
	}
}

func attr(text, name string) (string, bool) {
	for _, q := range []string{`"`, `'`} {
		key := name + "=" + q
		i := strings.Index(text, key)
		if i < 0 {
			continue
		}
		rest := text[i+len(key):]
		if j := strings.Index(rest, q); j >= 0 {
			return rest[:j], true
		}
	}
	return "", false
}

func (l *lexer) blockComment() {
	end := strings.Index(l.src[l.pos+2:], "*/")
	if end < 0 {
		l.opaque = "unterminated block comment"
		return
	}
	l.pos += end + 4
}

func (l *lexer) regexAllowed() bool {
	if len(l.toks) == 0 {
		return true
	}
	t := l.toks[len(l.toks)-1]
	switch t.kind {
	case tokIdent:
		return regexAfter[t.text]
	case tokPunct:
		return t.text != ")" && t.text != "]" && t.text != "}"
	}
	return false
}

func (l *lexer) regex() {
	start := l.pos
	l.pos++
	inClass := false
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == '\n' || c == '\r':
			l.pos = start + 1
			l.emit(tokPunct, "/", false)
			return
		case c == '\\':
			l.pos += 2
			continue
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			l.pos++
			for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
				l.pos++
			}
			l.emit(tokOther, "", false)
			return
		}
		l.pos++
	}
	l.pos = start + 1
	l.emit(tokPunct, "/", false)
}

func (l *lexer) quoted(q byte) {
	start := l.pos
	l.pos++
	plain := true
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == q:
			l.pos++
			text, ok := unescape(l.src[start+1 : l.pos-1])
			l.emit(tokString, text, plain && ok)
			return
		case c == '\\':
			l.pos += 2
			continue
		case c == '\n' || c == '\r':
			l.pos = start + 1
			l.emit(tokPunct, string(q), false)
			return
		}
		l.pos++
	}
	l.pos = start + 1
	l.emit(tokPunct, string(q), false)
}

func unescape(s string) (string, bool) {
	if !strings.Contains(s, `\`) {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i >= len(s) || !strings.ContainsRune(`\'"/`+"`", rune(s[i])) {
			return "", false
		}
		b.WriteByte(s[i])
	}
	return b.String(), true
}

func (l *lexer) template() {
	start := l.pos
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == '`':
			text, ok := unescape(l.src[start:l.pos])
			l.pos++
			l.emit(tokTemplate, text, ok)
			return
		case c == '\\':
			l.pos += 2
			continue
		case c == '$' && l.at(1) == '{':
			l.pos += 2
			l.emit(tokTemplate, "", false)
			l.braces = append(l.braces, true)
			return
		}
		l.pos++
	}
	l.opaque = "unterminated template literal"
}

func (l *lexer) closeBrace() {
	l.pos++
	n := len(l.braces)
	if n > 0 && l.braces[n-1] {
		l.braces = l.braces[:n-1]
		l.template()
		return
	}
	if n > 0 {
		l.braces = l.braces[:n-1]
	}
	l.emit(tokPunct, "}", false)
}

func literal(t token) (string, bool) {
	return t.text, (t.kind == tokString || t.kind == tokTemplate) && t.plain
}

func isPunct(t token, p string) bool {
	return t.kind == tokPunct && t.text == p
}

func isIdent(t token, name string) bool {
	return t.kind == tokIdent && t.text == name
}

type matcher struct {
	toks   []token
	refs   []ref
	opaque string
}

func match(toks []token) ([]ref, string) {
	m := &matcher{toks: toks}
	for i, t := range toks {
		if t.kind != tokIdent {
			continue
		}
		if i > 0 && isPunct(toks[i-1], ".") {
			m.memberAt(i)
			continue
		}
		switch t.text {
		case "import":
			m.importAt(i)
		case "export":
			m.fromClause(i + 1)
		case "require":
			m.requireAt(i)
		case "jest":
			m.jestAt(i)
		case "createRequire":
			m.flag("createRequire")
		case "eval", "Function":
			if isPunct(m.tok(i+1), "(") {
				m.flag(t.text + "()")
			}
		}
	}
	return m.refs, m.opaque
}

func (m *matcher) memberAt(i int) {
	name, called := m.toks[i].text, isPunct(m.tok(i+1), "(")
	switch {
	case name == "require" && i > 1 && loadsByMember(m.toks[i-2]), name == "_load" && called:
		m.flag("." + name)
	case jestMethods[name] && i > 1 && isPunct(m.toks[i-2], ")"):
		m.jestCall(i)
	}
}

func loadsByMember(owner token) bool {
	return isPunct(owner, ")") || isPunct(owner, "]") || isIdent(owner, "module") || isIdent(owner, "main") || isIdent(owner, "parent")
}

func (m *matcher) flag(what string) {
	if m.opaque == "" {
		m.opaque = what + " hides what the module loads"
	}
}

func (m *matcher) tok(i int) token {
	if i < len(m.toks) {
		return m.toks[i]
	}
	return token{kind: tokOther}
}

func (m *matcher) call(i int, kind refKind, what string) {
	if !isPunct(m.tok(i), "(") {
		return
	}
	spec, ok := literal(m.tok(i + 1))
	next := m.tok(i + 2)
	if ok && (isPunct(next, ")") || isPunct(next, ",")) {
		m.refs = append(m.refs, ref{spec, kind})
		return
	}
	if m.opaque == "" {
		m.opaque = "non-literal " + what
	}
}

func (m *matcher) importAt(i int) {
	next := m.tok(i + 1)
	switch {
	case isPunct(next, "("):
		m.call(i+1, kindDynamic, "import()")
	case isPunct(next, "."):
		if isIdent(m.tok(i+2), "meta") && isPunct(m.tok(i+3), ".") && strings.HasPrefix(m.tok(i+4).text, "glob") {
			m.flag("import.meta.glob")
		}
	case next.kind == tokString:
		if spec, ok := literal(next); ok {
			m.refs = append(m.refs, ref{spec, kindStatic})
		} else if m.opaque == "" {
			m.opaque = "escaped import specifier"
		}
	default:
		m.fromClause(i + 1)
	}
}

func (m *matcher) fromClause(j int) {
	for ; j < len(m.toks); j++ {
		t := m.toks[j]
		if isIdent(t, "from") {
			if spec, ok := literal(m.tok(j + 1)); ok && m.tok(j+1).kind == tokString {
				m.refs = append(m.refs, ref{spec, kindStatic})
				return
			}
			continue
		}
		if t.kind == tokIdent || t.kind == tokString {
			continue
		}
		if t.kind == tokPunct && strings.Contains("{},*", t.text) {
			continue
		}
		return
	}
}

func (m *matcher) requireAt(i int) {
	next := m.tok(i + 1)
	switch {
	case isPunct(next, ".") && isIdent(m.tok(i+2), "context"):
		m.flag("require.context")
	case isPunct(next, ".") && m.tok(i+2).kind == tokIdent:
		m.call(i+3, kindRequire, "require."+m.tok(i+2).text+"()")
	case isPunct(next, "("):
		m.call(i+1, kindRequire, "require()")
	case isPunct(next, ":") && i > 0 && (isPunct(m.tok(i-1), "{") || isPunct(m.tok(i-1), ",")):
	default:
		m.flag("require used as a value")
	}
}

func (m *matcher) jestAt(i int) {
	next := m.tok(i + 1)
	switch {
	case isPunct(next, "."):
		if jestMethods[m.tok(i+2).text] {
			m.jestCall(i + 2)
		}
	case i > 0 && isIdent(m.toks[i-1], "typeof"):
	case m.listed(i) && (isPunct(next, ":") != m.binds(i)):
	default:
		m.flag("jest used as a value")
	}
}

func (m *matcher) jestCall(i int) {
	what := "jest." + m.toks[i].text
	at := m.pastTypes(i + 1)
	if !isPunct(m.tok(at), "(") {
		m.flag(what + " used as a value")
		return
	}
	m.call(at, kindMock, what+"()")
}

func (m *matcher) pastTypes(i int) int {
	if !isPunct(m.tok(i), "<") {
		return i
	}
	for depth := 0; i < len(m.toks); i++ {
		switch {
		case isPunct(m.toks[i], "<"):
			depth++
		case isPunct(m.toks[i], ">") && !isPunct(m.toks[i-1], "="):
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return i
}

func (m *matcher) listed(i int) bool {
	next := m.tok(i + 1)
	return i > 0 && (isPunct(m.toks[i-1], "{") || isPunct(m.toks[i-1], ",")) && (isPunct(next, ":") || isPunct(next, ",") || isPunct(next, "}"))
}

func (m *matcher) binds(i int) bool {
	for j := i + 1; j < len(m.toks); j++ {
		switch t := m.toks[j]; {
		case isPunct(t, "}"):
			return isIdent(m.tok(j+1), "from") || isPunct(m.tok(j+1), "=")
		case t.kind != tokIdent && !isPunct(t, ",") && !isPunct(t, ":"):
			return false
		}
	}
	return false
}
