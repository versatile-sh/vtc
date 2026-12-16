package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/port"
)

const wayShown = 3

func wayLine(w *port.Way) string {
	if w == nil || len(w.Cut) == 0 {
		return ""
	}
	cut := make([]string, 0, wayShown+1)
	for i, c := range w.Cut {
		if i == wayShown {
			cut = append(cut, fmt.Sprintf("%d more", len(w.Cut)-wayShown))
			break
		}
		cut = append(cut, fmt.Sprintf("%s (%s alone) into %d processes", c.Name, wayTime(c.Recorded), c.Processes))
	}
	return fmt.Sprintf("cut %s, because one process per package would take %s by the recorded times: expected %s, took %s",
		strings.Join(cut, ", "), wayTime(w.Plain), wayTime(w.Expected), wayTime(w.Took))
}

func wayTime(d time.Duration) string { return fmt.Sprintf("%.1fs", d.Seconds()) }
