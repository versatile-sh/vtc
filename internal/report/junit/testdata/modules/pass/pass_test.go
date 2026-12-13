package pass

import "testing"

func TestAdd(t *testing.T) {
	if 1+1 != 2 {
		t.Fatal("math")
	}
}

func TestSkip(t *testing.T) {
	t.Skip("later")
}
