package shard

import "testing"

func TestOne(t *testing.T) {
	if 2*2 != 4 {
		t.Fatal("one")
	}
}

func TestTwo(t *testing.T) {
	if 3*3 != 9 {
		t.Fatal("two")
	}
}
