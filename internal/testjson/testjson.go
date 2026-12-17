// Package testjson reads the events of go test -json a line at a time, as encoding/json would and several times faster.
package testjson

import (
	"encoding/json"
	"strconv"
	"time"
	"unicode/utf8"
)

const (
	keyAction = 1 << iota
	keyPackage
	keyImportPath
	keyTest
	keyOutput
	keyElapsed
	keyFailedBuild
	keyTime
)

// Event is one line of go test -json; Time and Elapsed are the raw values, read by When and Seconds.
type Event struct {
	Time        json.RawMessage
	Action      string
	Package     string
	ImportPath  string
	Test        string
	Output      string
	Elapsed     json.RawMessage
	FailedBuild string
}

const null = "null"

// When returns the time of the event, zero when it has none, and false for a value that is not a time.
func (e Event) When() (time.Time, bool) {
	var at time.Time
	if len(e.Time) == 0 {
		return at, true
	}
	err := at.UnmarshalJSON(e.Time)
	return at, err == nil
}

// Seconds returns the elapsed seconds of the event, nil when it has none, and false for a value that is not a number.
func (e Event) Seconds() (*float64, bool) {
	if len(e.Elapsed) == 0 || string(e.Elapsed) == null {
		return nil, true
	}
	f, err := strconv.ParseFloat(string(e.Elapsed), 64)
	if err != nil {
		return nil, false
	}
	return &f, true
}

var eventKeys = [...]string{"Action", "Package", "ImportPath", "Test", "Output", "Elapsed", "FailedBuild", "Time"}

// Decoder reads one stream; it keeps the names it met, and an Event it returns is good until the line it came from changes.
type Decoder struct {
	names map[string]string
	test  string
	buf   []byte
}

// NewDecoder returns a Decoder for one stream.
func NewDecoder() *Decoder {
	return &Decoder{names: map[string]string{}}
}

// Parse returns the event of one line, and false for a line that json.Unmarshal refuses.
func (d *Decoder) Parse(line []byte) (Event, bool) {
	var e Event
	if d.decode(line, &e) {
		return e, true
	}
	return unmarshal(line)
}

func unmarshal(line []byte) (Event, bool) {
	var e Event
	if json.Unmarshal(line, &e) != nil {
		return Event{}, false
	}
	return e, true
}

func (d *Decoder) decode(line []byte, e *Event) bool {
	i := skipSpace(line, 0)
	if i >= len(line) || line[i] != '{' {
		return false
	}
	i = skipSpace(line, i+1)
	if i < len(line) && line[i] == '}' {
		return skipSpace(line, i+1) == len(line)
	}
	var others [4]string
	seen, n := 0, 0
	for {
		key, escaped, next, ok := scanString(line, i)
		if !ok || escaped {
			return false
		}
		i = skipSpace(line, next)
		if i >= len(line) || line[i] != ':' {
			return false
		}
		i = skipSpace(line, i+1)
		name := line[key[0]:key[1]]
		bit := keyBit(name)
		if bit < 0 || seen&bit != 0 {
			return false
		}
		if bit == 0 {
			if n == len(others) {
				return false
			}
			for _, o := range others[:n] {
				if o == string(name) {
					return false
				}
			}
			others[n] = d.name(name)
			n++
		}
		seen |= bit
		if i, ok = d.value(line, i, bit, e); !ok {
			return false
		}
		i = skipSpace(line, i)
		if i >= len(line) {
			return false
		}
		switch line[i] {
		case ',':
			i = skipSpace(line, i+1)
		case '}':
			return skipSpace(line, i+1) == len(line)
		default:
			return false
		}
	}
}

func (d *Decoder) value(line []byte, i, bit int, e *Event) (int, bool) {
	if i >= len(line) {
		return 0, false
	}
	switch {
	case bit == keyElapsed:
		end, ok := scanNumber(line, i)
		if ok {
			e.Elapsed = line[i:end]
		}
		return end, ok
	case bit == 0:
		return skipValue(line, i)
	case line[i] != '"':
		return 0, false
	}
	span, escaped, end, ok := scanString(line, i)
	if !ok {
		return 0, false
	}
	raw := line[span[0]:span[1]]
	if bit == keyTime {
		e.Time = line[i:end]
		return end, true
	}
	if escaped {
		d.buf = unescape(d.buf[:0], raw)
		raw = d.buf
	}
	switch bit {
	case keyAction:
		e.Action = action(raw)
	case keyPackage:
		e.Package = d.name(raw)
	case keyImportPath:
		e.ImportPath = d.name(raw)
	case keyFailedBuild:
		e.FailedBuild = d.name(raw)
	case keyTest:
		if string(raw) != d.test {
			d.test = string(raw)
		}
		e.Test = d.test
	case keyOutput:
		e.Output = string(raw)
	}
	return end, true
}

func (d *Decoder) name(raw []byte) string {
	if s, ok := d.names[string(raw)]; ok {
		return s
	}
	s := string(raw)
	d.names[s] = s
	return s
}

func action(raw []byte) string {
	switch string(raw) {
	case "output":
		return "output"
	case "run":
		return "run"
	case "pass":
		return "pass"
	case "fail":
		return "fail"
	case "skip":
		return "skip"
	case "start":
		return "start"
	case "pause":
		return "pause"
	case "cont":
		return "cont"
	case "bench":
		return "bench"
	case "build-output":
		return "build-output"
	case "build-fail":
		return "build-fail"
	}
	return string(raw)
}

func keyBit(key []byte) int {
	for n, k := range eventKeys {
		if string(key) == k {
			return 1 << n
		}
	}
	for _, c := range key {
		if c >= utf8.RuneSelf {
			return -1
		}
	}
	for _, k := range eventKeys {
		if foldsTo(key, k) {
			return -1
		}
	}
	return 0
}

func foldsTo(key []byte, name string) bool {
	n := 0
	for _, c := range key {
		if c == '_' || c == '-' {
			continue
		}
		if n == len(name) || c|0x20 != name[n]|0x20 {
			return false
		}
		n++
	}
	return n == len(name)
}

func skipSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

func skipValue(b []byte, i int) (int, bool) {
	switch c := b[i]; {
	case c == '"':
		_, _, end, ok := scanString(b, i)
		return end, ok
	case c == '-' || (c >= '0' && c <= '9'):
		return scanNumber(b, i)
	}
	for _, lit := range [...]string{"true", "false", "null"} {
		if len(b)-i >= len(lit) && string(b[i:i+len(lit)]) == lit {
			return i + len(lit), true
		}
	}
	return 0, false
}

func scanString(b []byte, i int) (span [2]int, escaped bool, end int, ok bool) {
	if i >= len(b) || b[i] != '"' {
		return span, false, 0, false
	}
	high := false
	for j := i + 1; j < len(b); {
		switch c := b[j]; {
		case c == '"':
			if high && !utf8.Valid(b[i+1:j]) {
				return span, false, 0, false
			}
			return [2]int{i + 1, j}, escaped, j + 1, true
		case c == '\\':
			n := escapeLen(b, j)
			if n == 0 {
				return span, false, 0, false
			}
			escaped = true
			j += n
		case c < 0x20:
			return span, false, 0, false
		default:
			high = high || c >= utf8.RuneSelf
			j++
		}
	}
	return span, false, 0, false
}

func escapeLen(b []byte, j int) int {
	if j+1 >= len(b) {
		return 0
	}
	switch b[j+1] {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		return 2
	case 'u':
		r, ok := hex4(b, j+2)
		if !ok || !utf8.ValidRune(r) {
			return 0
		}
		return 6
	}
	return 0
}

func hex4(b []byte, i int) (rune, bool) {
	if i+4 > len(b) {
		return 0, false
	}
	var r rune
	for _, c := range b[i : i+4] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

func unescape(dst, raw []byte) []byte {
	for j := 0; j < len(raw); {
		c := raw[j]
		if c != '\\' {
			dst = append(dst, c)
			j++
			continue
		}
		switch raw[j+1] {
		case 'b':
			dst = append(dst, '\b')
		case 'f':
			dst = append(dst, '\f')
		case 'n':
			dst = append(dst, '\n')
		case 'r':
			dst = append(dst, '\r')
		case 't':
			dst = append(dst, '\t')
		case 'u':
			r, _ := hex4(raw, j+2)
			dst = utf8.AppendRune(dst, r)
			j += 6
			continue
		default:
			dst = append(dst, raw[j+1])
		}
		j += 2
	}
	return dst
}

func scanNumber(b []byte, i int) (int, bool) {
	if i < len(b) && b[i] == '-' {
		i++
	}
	switch {
	case i < len(b) && b[i] == '0':
		i++
	case i < len(b) && b[i] >= '1' && b[i] <= '9':
		i = digits(b, i)
	default:
		return 0, false
	}
	if i < len(b) && b[i] == '.' {
		j := digits(b, i+1)
		if j == i+1 {
			return 0, false
		}
		i = j
	}
	if i < len(b) && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < len(b) && (b[i] == '+' || b[i] == '-') {
			i++
		}
		j := digits(b, i)
		if j == i {
			return 0, false
		}
		i = j
	}
	return i, true
}

func digits(b []byte, i int) int {
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	return i
}
