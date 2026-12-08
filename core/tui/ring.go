package tui

import (
	"strings"
	"unicode/utf8"
)

// DefaultLines is how many output lines the log pane keeps per task; the full log stays in the run directory.
const DefaultLines = 5000

// MaxLineBytes caps one kept line, so output without newlines cannot grow the pane.
const MaxLineBytes = 2048

const (
	maxSequence = 64
	maxString   = 4096
)

type parse int

const (
	ground parse = iota
	escape
	csi
	str
	strEscape
)

// Ring keeps the last lines of a task's output, sanitised to printable text and SGR colours.
type Ring struct {
	lines    []string
	head     int
	count    int
	dropped  int
	cur      strings.Builder
	curWidth int
	cut      bool
	cr       bool
	state    parse
	seq      []byte
	seqBad   bool
	strLen   int
	pending  []byte
}

// NewRing returns a ring that keeps at most capacity complete lines.
func NewRing(capacity int) *Ring {
	return &Ring{lines: make([]string, max(1, capacity))}
}

// Write sanitises p and appends it; escape sequences and runes split across writes are joined.
func (r *Ring) Write(p []byte) (int, error) {
	for i := 0; i < len(p); {
		if n := r.plain(p[i:]); n > 0 {
			i += n
			continue
		}
		r.feed(p[i])
		i++
	}
	return len(p), nil
}

func (r *Ring) plain(p []byte) int {
	if r.state != ground || r.cr || r.cut || len(r.pending) > 0 {
		return 0
	}
	n := 0
	for n < len(p) && p[n] >= 0x20 && p[n] < 0x7f {
		n++
	}
	if n == 0 {
		return 0
	}
	keep := min(n, MaxLineBytes-r.cur.Len())
	r.cur.Write(p[:keep])
	r.curWidth += keep
	if keep < n {
		r.cut = true
		r.cur.WriteString("…")
	}
	return n
}

// Dropped is how many lines left the ring from the front.
func (r *Ring) Dropped() int {
	return r.dropped
}

// Total is the absolute index after the last line, counting the dropped ones and the open line.
func (r *Ring) Total() int {
	n := r.dropped + r.count
	if r.cur.Len() > 0 {
		n++
	}
	return n
}

// Line returns the line at absolute index i, or "" when it is not kept.
func (r *Ring) Line(i int) string {
	i -= r.dropped
	switch {
	case i < 0:
		return ""
	case i < r.count:
		return r.lines[(r.head+i)%len(r.lines)]
	case i == r.count:
		return r.cur.String()
	default:
		return ""
	}
}

// Bytes is the size of the kept text.
func (r *Ring) Bytes() int {
	n := r.cur.Len()
	for i := range r.count {
		n += len(r.lines[(r.head+i)%len(r.lines)])
	}
	return n
}

func (r *Ring) feed(c byte) {
	switch r.state {
	case escape:
		r.onEscape(c)
	case csi:
		r.onCSI(c)
	case str:
		r.strLen++
		switch {
		case c == 0x07 || r.strLen > maxString:
			r.state = ground
		case c == 0x1b:
			r.state = strEscape
		}
	case strEscape:
		if c == '\\' {
			r.state = ground
			return
		}
		r.state = str
		r.feed(c)
	default:
		r.onGround(c)
	}
}

func (r *Ring) onEscape(c byte) {
	switch c {
	case '[':
		r.state, r.seq, r.seqBad = csi, r.seq[:0], false
	case ']', 'P', 'X', '^', '_':
		r.state, r.strLen = str, 0
	case 0x1b:
	default:
		if c < 0x20 || c > 0x2f {
			r.state = ground
		}
	}
}

func (r *Ring) onCSI(c byte) {
	switch {
	case c >= 0x40 && c <= 0x7e:
		r.state = ground
		if c == 'm' && !r.seqBad && !r.cut && r.cur.Len()+len(r.seq)+3 <= MaxLineBytes {
			r.cur.WriteString("\x1b[")
			r.cur.Write(r.seq)
			r.cur.WriteByte('m')
		}
	case c == 0x1b:
		r.state = escape
	case (c >= '0' && c <= '9') || c == ';':
		if len(r.seq) >= maxSequence {
			r.seqBad = true
			return
		}
		r.seq = append(r.seq, c)
	case c >= 0x20 && c <= 0x3f:
		r.seqBad = true
	case c < 0x20:
	default:
		r.seqBad = true
	}
}

func (r *Ring) onGround(c byte) {
	if r.cr {
		r.cr = false
		if c == '\n' {
			r.newline()
			return
		}
		r.cur.Reset()
		r.curWidth, r.cut = 0, false
	}
	if len(r.pending) > 0 || c >= 0x80 {
		r.pending = append(r.pending, c)
		if !utf8.FullRune(r.pending) {
			return
		}
		ru, size := utf8.DecodeRune(r.pending)
		rest := append([]byte(nil), r.pending[size:]...)
		r.pending = r.pending[:0]
		r.text(ru)
		for _, b := range rest {
			r.feed(b)
		}
		return
	}
	switch {
	case c == 0x1b:
		r.state = escape
	case c == '\n':
		r.newline()
	case c == '\r':
		r.cr = true
	case c == '\t':
		for range 8 - r.curWidth%8 {
			r.text(' ')
		}
	case c < 0x20 || c == 0x7f:
	default:
		r.text(rune(c))
	}
}

func (r *Ring) text(ru rune) {
	if (ru >= 0x80 && ru <= 0x9f) || (ru >= 0x202a && ru <= 0x202e) || (ru >= 0x2066 && ru <= 0x2069) {
		return
	}
	if r.cut {
		return
	}
	if r.cur.Len()+utf8.RuneLen(ru) > MaxLineBytes {
		r.cut = true
		r.cur.WriteString("…")
		return
	}
	r.cur.WriteRune(ru)
	r.curWidth += RuneWidth(ru)
}

func (r *Ring) newline() {
	line := r.cur.String()
	r.cur.Reset()
	r.curWidth, r.cut = 0, false
	if r.count < len(r.lines) {
		r.lines[(r.head+r.count)%len(r.lines)] = line
		r.count++
		return
	}
	r.lines[r.head] = line
	r.head = (r.head + 1) % len(r.lines)
	r.dropped++
}
