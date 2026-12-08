// Package term formats what the inspection commands print: aligned tables, human durations, sizes, sparklines and colour.
package term

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// Palette paints text with ANSI colours when On and returns it unchanged otherwise.
type Palette struct{ On bool }

// PaletteFor turns colour on only when w is a terminal and neither NO_COLOR nor TERM=dumb asks for plain text.
func PaletteFor(w io.Writer, environ []string) Palette {
	f, ok := w.(*os.File)
	if !ok {
		return Palette{}
	}
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return Palette{}
	}
	for _, kv := range environ {
		if v, found := strings.CutPrefix(kv, "NO_COLOR="); found && v != "" {
			return Palette{}
		}
		if kv == "TERM=dumb" {
			return Palette{}
		}
	}
	return Palette{On: true}
}

func (p Palette) wrap(code, s string) string {
	if !p.On || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Bold makes s bold.
func (p Palette) Bold(s string) string { return p.wrap("1", s) }

// Dim makes s faint.
func (p Palette) Dim(s string) string { return p.wrap("2", s) }

// Red colours s red.
func (p Palette) Red(s string) string { return p.wrap("31", s) }

// Green colours s green.
func (p Palette) Green(s string) string { return p.wrap("32", s) }

// Yellow colours s yellow.
func (p Palette) Yellow(s string) string { return p.wrap("33", s) }

// Col is one table column: its heading and whether its cells align right.
type Col struct {
	Head  string
	Right bool
}

// Table prints cols and rows with two spaces between columns, each padded to its widest cell. paint, when set,
// styles a padded cell; the heading row is dimmed.
func Table(w io.Writer, p Palette, cols []Col, rows [][]string, paint func(row, col int, cell string) string) {
	width := make([]int, len(cols))
	for i, c := range cols {
		width[i] = utf8.RuneCountInString(c.Head)
	}
	for _, r := range rows {
		for i := range cols {
			width[i] = max(width[i], utf8.RuneCountInString(cell(r, i)))
		}
	}
	line := func(get func(i int) string, style func(i int, s string) string) {
		var b strings.Builder
		for i, c := range cols {
			text := get(i)
			pad := strings.Repeat(" ", width[i]-utf8.RuneCountInString(text))
			switch {
			case c.Right:
				text = pad + text
			case i < len(cols)-1:
				text += pad
			}
			if i > 0 {
				b.WriteString("  ")
			}
			b.WriteString(style(i, text))
		}
		fmt.Fprintln(w, b.String())
	}
	line(func(i int) string { return cols[i].Head }, func(_ int, s string) string { return p.Dim(s) })
	for n, r := range rows {
		line(func(i int) string { return cell(r, i) }, func(i int, s string) string {
			if paint == nil {
				return s
			}
			return paint(n, i, s)
		})
	}
}

func cell(row []string, i int) string {
	if i < len(row) {
		return row[i]
	}
	return ""
}

// Dur renders a duration in milliseconds as 850ms, 4.2s, 1m12s or 1h05m.
func Dur(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case ms < 0:
		return "-"
	case d < time.Second:
		return fmt.Sprintf("%dms", ms)
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// MB renders kibibytes as whole megabytes, or - when nothing was measured.
func MB(kib int64) string {
	if kib <= 0 {
		return "-"
	}
	return fmt.Sprintf("%d MB", (kib+512)/1024)
}

// Ago renders how long before now t was: now, 5m ago, 3h ago, 2d ago, or the date after 30 days.
func Ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero():
		return "-"
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return t.UTC().Format("2006-01-02")
}

// Spark draws values as one block character each, scaled between their minimum and maximum.
func Spark(values []int64) string {
	blocks := []rune("▁▂▃▄▅▆▇█")
	if len(values) == 0 {
		return ""
	}
	lo, hi := values[0], values[0]
	for _, v := range values {
		lo, hi = min(lo, v), max(hi, v)
	}
	out := make([]rune, len(values))
	for i, v := range values {
		step := 0
		if hi > lo {
			step = int((v - lo) * int64(len(blocks)-1) / (hi - lo))
		}
		out[i] = blocks[step]
	}
	return string(out)
}

// Trend renders the change of latest against base as +12%, -8% or =, and - when base is not positive.
func Trend(latest, base int64) string {
	if base <= 0 {
		return "-"
	}
	pct := (latest - base) * 100 / base
	switch {
	case pct > -3 && pct < 3:
		return "="
	case pct > 0:
		return fmt.Sprintf("+%d%%", pct)
	}
	return fmt.Sprintf("%d%%", pct)
}
