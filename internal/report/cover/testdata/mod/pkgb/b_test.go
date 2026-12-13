package pkgb

import "testing"

func TestVia(t *testing.T) {
	if Via() != 6 {
		t.Fatal(Via())
	}
}

func TestOnlyBEmpty(t *testing.T) {
	if OnlyB("") != 0 {
		t.Fatal()
	}
}

func TestOnlyBText(t *testing.T) {
	if OnlyB("ab") != 2 {
		t.Fatal()
	}
}

func TestSameLineA(t *testing.T) {
	if SameLine(true, false) != 1 {
		t.Fatal()
	}
}

func TestSameLineB(t *testing.T) {
	if SameLine(false, true) != 2 {
		t.Fatal()
	}
}
