package fail

import "testing"

func TestAlways(t *testing.T) {
	t.Fatal("always")
}
