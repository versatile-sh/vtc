package pkga

import "testing"

func TestHitPos(t *testing.T) {
	if Hit(2) != 3 {
		t.Fatal()
	}
}

func TestHitZero(t *testing.T) {
	if Hit(0) != 0 {
		t.Fatal()
	}
}

func TestOnlyA(t *testing.T) {
	if OnlyA() != 1 {
		t.Fatal()
	}
}

func TestExtra(t *testing.T) {
	if Extra(true) != 2 {
		t.Fatal()
	}
}
