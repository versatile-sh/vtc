package billing

import (
	"testing"
	"time"
)

func check(t *testing.T, lines []int, discount, want int) {
	t.Helper()
	time.Sleep(time.Second)
	if got := Total(lines, discount); got != want {
		t.Fatalf("Total(%v, %d) = %d, want %d", lines, discount, got, want)
	}
}

func TestInvoice(t *testing.T)  { check(t, []int{100, 200}, 0, 300) }
func TestDiscount(t *testing.T) { check(t, []int{100, 200}, 50, 250) }
func TestRefund(t *testing.T)   { check(t, []int{100}, 300, 0) }
func TestEmpty(t *testing.T)    { check(t, nil, 0, 0) }
