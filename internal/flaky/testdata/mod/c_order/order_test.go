package order

import "testing"

var leadRan bool

func TestLead(t *testing.T) {
	leadRan = true
}

func TestFollow(t *testing.T) {
	if leadRan {
		t.Fatal("ran after TestLead")
	}
}
