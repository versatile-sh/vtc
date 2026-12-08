package term

import (
	"io"
	"strconv"
	"strings"
	"time"
)

// MaxFrameRate is how many times a second the screen is redrawn at most.
const MaxFrameRate = 20

const (
	enter      = "\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[H\x1b[2J"
	leave      = "\x1b[0m\x1b[?7h\x1b[?25h\x1b[?1049l"
	syncBegin  = "\x1b[?2026h"
	syncEnd    = "\x1b[?2026l"
	clearPaint = "\x1b[H\x1b[2J"
)

// Renderer writes frames to a terminal: only the lines that changed, and at most once per interval.
type Renderer struct {
	w     io.Writer
	every time.Duration
	last  time.Time
	drawn bool
	prev  []string
	full  bool
}

// NewRenderer returns a renderer that draws at most MaxFrameRate frames a second.
func NewRenderer(w io.Writer) *Renderer {
	return &Renderer{w: w, every: time.Second / MaxFrameRate, full: true}
}

// Due reports whether a frame may be drawn at now.
func (r *Renderer) Due(now time.Time) bool {
	return !r.drawn || now.Sub(r.last) >= r.every
}

// Invalidate makes the next frame repaint the whole screen, as after a resize.
func (r *Renderer) Invalidate() {
	r.full = true
}

// Draw writes the lines of lines that differ from the last frame, in one write.
func (r *Renderer) Draw(lines []string, now time.Time) error {
	r.drawn, r.last = true, now
	var b strings.Builder
	if r.full {
		b.WriteString(clearPaint)
	}
	for i, l := range lines {
		if !r.full && i < len(r.prev) && r.prev[i] == l {
			continue
		}
		b.WriteString("\x1b[")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(";1H")
		b.WriteString(l)
	}
	r.full = false
	r.prev = append(r.prev[:0], lines...)
	if b.Len() == 0 {
		return nil
	}
	_, err := io.WriteString(r.w, syncBegin+b.String()+syncEnd)
	return err
}
