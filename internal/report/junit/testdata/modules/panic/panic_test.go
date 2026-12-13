package panicmod

import "testing"

func TestCrash(t *testing.T) {
	go func() { panic("boom") }()
	select {}
}
