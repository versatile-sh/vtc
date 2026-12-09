package ledger

import (
	"testing"
	"time"
)

func check(t *testing.T, wait time.Duration, entries []int, want int) {
	t.Helper()
	time.Sleep(wait)
	if got := Balance(entries); got != want {
		t.Fatalf("Balance(%v) = %d, want %d", entries, got, want)
	}
}

func TestPost(t *testing.T)      { check(t, 2*time.Second, []int{500}, 500) }
func TestReconcile(t *testing.T) { check(t, 2*time.Second, []int{500, -200}, 300) }
func TestClose(t *testing.T)     { check(t, 5*time.Second, []int{500, -500}, 0) }
