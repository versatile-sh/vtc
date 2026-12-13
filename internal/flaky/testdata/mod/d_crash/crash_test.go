package crash

import "testing"

func TestCrash(t *testing.T) {
	go func() { panic("binary killed") }()
	select {}
}
