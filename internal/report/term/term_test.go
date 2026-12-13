package term_test

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/report/term"
)

func TestDurRendersHumanUnits(t *testing.T) {
	for ms, want := range map[int64]string{0: "0ms", 850: "850ms", 4210: "4.2s", 59900: "59.9s", 72000: "1m12s", 3900000: "1h05m", -1: "-"} {
		if got := term.Dur(ms); got != want {
			t.Errorf("Dur(%d) = %q, want %q", ms, got, want)
		}
	}
}

func TestMBRoundsKibibytesAndDashesWhenUnmeasured(t *testing.T) {
	if got := term.MB(0); got != "-" {
		t.Errorf("MB(0) = %q", got)
	}
	if got := term.MB(307200); got != "300 MB" {
		t.Errorf("MB(307200) = %q", got)
	}
}

func TestAgoNamesTheDistance(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for ago, want := range map[time.Duration]string{10 * time.Second: "now", 5 * time.Minute: "5m ago", 3 * time.Hour: "3h ago", 49 * time.Hour: "2d ago", 40 * 24 * time.Hour: "2026-10-29"} {
		if got := term.Ago(now, now.Add(-ago)); got != want {
			t.Errorf("Ago(%v) = %q, want %q", ago, got, want)
		}
	}
}

func TestSparkScalesBetweenMinAndMax(t *testing.T) {
	if got := term.Spark([]int64{1, 4, 8}); got != "▁▄█" {
		t.Errorf("Spark = %q", got)
	}
	if got := term.Spark([]int64{5, 5}); got != "▁▁" {
		t.Errorf("flat Spark = %q", got)
	}
}

func TestTrendIgnoresSmallChanges(t *testing.T) {
	for _, c := range []struct {
		latest, base int64
		want         string
	}{{112, 100, "+12%"}, {80, 100, "-20%"}, {101, 100, "="}, {5, 0, "-"}} {
		if got := term.Trend(c.latest, c.base); got != c.want {
			t.Errorf("Trend(%d,%d) = %q, want %q", c.latest, c.base, got, c.want)
		}
	}
}

func TestTableAlignsColumns(t *testing.T) {
	var b bytes.Buffer
	term.Table(&b, term.Palette{}, []term.Col{{Head: "NAME"}, {Head: "WALL", Right: true}}, [][]string{{"alpha", "1.0s"}, {"b", "12.0s"}}, nil)
	want := "NAME    WALL\nalpha   1.0s\nb      12.0s\n"
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}
}

func TestPaletteIsOnlyForTerminalsWithoutNoColor(t *testing.T) {
	if term.PaletteFor(&bytes.Buffer{}, nil).On {
		t.Error("a buffer is not a terminal")
	}
	tty, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	if !term.PaletteFor(tty, nil).On {
		t.Error("a character device is a terminal")
	}
	for _, env := range [][]string{{"NO_COLOR=1"}, {"TERM=dumb"}} {
		if term.PaletteFor(tty, env).On {
			t.Errorf("%v must switch colour off", env)
		}
	}
	if !term.PaletteFor(tty, []string{"NO_COLOR="}).On {
		t.Error("an empty NO_COLOR does not switch colour off")
	}
	if got := (term.Palette{On: true}).Red("x"); got != "\x1b[31mx\x1b[0m" {
		t.Errorf("Red = %q", got)
	}
	if got := (term.Palette{}).Red("x"); got != "x" {
		t.Errorf("plain Red = %q", got)
	}
}
