package term

import (
	"unicode/utf8"

	"github.com/versatile-sh/shinsoku/core/tui"
)

// Decoder turns terminal input bytes into keys, keeping an escape sequence or rune split across reads.
type Decoder struct {
	pending []byte
}

var sequences = map[string]tui.KeyCode{
	"A": tui.KeyUp, "B": tui.KeyDown, "C": tui.KeyRight, "D": tui.KeyLeft,
	"H": tui.KeyHome, "F": tui.KeyEnd, "1~": tui.KeyHome, "7~": tui.KeyHome, "4~": tui.KeyEnd, "8~": tui.KeyEnd,
	"5~": tui.KeyPageUp, "6~": tui.KeyPageDown,
}

// Feed decodes p; an escape byte that ends a read is the Esc key.
func (d *Decoder) Feed(p []byte) []tui.Key {
	buf := append(d.pending, p...)
	d.pending = nil
	var keys []tui.Key
	for i := 0; i < len(buf); {
		k, n, ok := decode(buf[i:])
		if n == 0 {
			d.pending = append([]byte(nil), buf[i:]...)
			break
		}
		if ok {
			keys = append(keys, k)
		}
		i += n
	}
	return keys
}

func decode(b []byte) (tui.Key, int, bool) {
	c := b[0]
	switch {
	case c == 0x1b:
		return escape(b)
	case c == '\t':
		return tui.Key{Code: tui.KeyTab}, 1, true
	case c == '\r' || c == '\n':
		return tui.Key{Code: tui.KeyEnter}, 1, true
	case c == 0x7f || c == 0x08:
		return tui.Key{Code: tui.KeyBackspace}, 1, true
	case c == 0x03:
		return tui.Key{Code: tui.KeyCtrlC}, 1, true
	case c < 0x20:
		return tui.Key{}, 1, false
	case c < 0x80:
		return tui.Key{Code: tui.KeyRune, Rune: rune(c)}, 1, true
	}
	if !utf8.FullRune(b) {
		return tui.Key{}, 0, false
	}
	r, n := utf8.DecodeRune(b)
	if r == utf8.RuneError {
		return tui.Key{}, n, false
	}
	return tui.Key{Code: tui.KeyRune, Rune: r}, n, true
}

func escape(b []byte) (tui.Key, int, bool) {
	if len(b) == 1 {
		return tui.Key{Code: tui.KeyEsc}, 1, true
	}
	if b[1] != '[' && b[1] != 'O' {
		return tui.Key{Code: tui.KeyEsc}, 1, true
	}
	for i := 2; i < len(b); i++ {
		if b[i] >= 0x40 && b[i] <= 0x7e {
			code, ok := sequences[string(b[2:i+1])]
			return tui.Key{Code: code}, i + 1, ok
		}
		if i > 16 {
			return tui.Key{}, i, false
		}
	}
	return tui.Key{}, 0, false
}
