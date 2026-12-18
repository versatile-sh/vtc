package catalog

import (
	"testing"
	"time"
)

func check(t *testing.T, wait time.Duration, code string, want int) {
	t.Helper()
	time.Sleep(wait)
	fault(t)
	if got := Price(code); got != want {
		t.Fatalf("Price(%q) = %d, want %d", code, got, want)
	}
}

func TestTea(t *testing.T)      { check(t, 20*time.Millisecond, "tea", 450) }
func TestCake(t *testing.T)     { check(t, 30*time.Millisecond, "cake", 1200) }
func TestBread(t *testing.T)    { check(t, 40*time.Millisecond, "bread", 700) }
func TestUnknown(t *testing.T)  { check(t, 50*time.Millisecond, "soup", 0) }
func TestEmpty(t *testing.T)    { check(t, 60*time.Millisecond, "", 0) }
func TestUpper(t *testing.T)    { check(t, 60*time.Millisecond, "TEA", 0) }
func TestSpace(t *testing.T)    { check(t, 70*time.Millisecond, " tea", 0) }
func TestPrefix(t *testing.T)   { check(t, 80*time.Millisecond, "te", 0) }
func TestSuffix(t *testing.T)   { check(t, 90*time.Millisecond, "cakes", 0) }
func TestRepeated(t *testing.T) { check(t, 100*time.Millisecond, "bread", 700) }
