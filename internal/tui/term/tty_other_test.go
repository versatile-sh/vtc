//go:build !linux && !darwin

package term

import (
	"strings"
	"testing"
)

func TestChooseWithoutAnInteractiveInterfaceFallsBackToStream(t *testing.T) {
	t.Parallel()
	tty := Request{StdinTTY: true, StdoutTTY: true, Term: "xterm-256color"}
	if ui, notice, err := Choose(tty); err != nil || ui != UIStream || notice != "" {
		t.Fatalf("auto: %q %q %v", ui, notice, err)
	}
	tty.UI = UITUI
	if ui, notice, err := Choose(tty); err != nil || ui != UIStream || !strings.Contains(notice, "no interactive interface") {
		t.Fatalf("tui: %q %q %v", ui, notice, err)
	}
}
