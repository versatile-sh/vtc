package pkgc

import "testing"

func TestBoth(t *testing.T) {
	if Both() != 3 {
		t.Fatal(Both())
	}
}

func TestUnusedNeg(t *testing.T) {
	if UnusedBranch(-2) != -1 {
		t.Fatal()
	}
}

func TestUnusedPos(t *testing.T) {
	if UnusedBranch(5) != 5 {
		t.Fatal()
	}
}
