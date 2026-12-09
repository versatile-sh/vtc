package accounts

import (
	"os"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	time.Sleep(2 * time.Second)
	os.Exit(m.Run())
}

func TestOpen(t *testing.T) {
	time.Sleep(time.Second)
	var a Account
	if a.Frozen() {
		t.Fatal("a new account is frozen")
	}
}

func TestFreeze(t *testing.T) {
	time.Sleep(time.Second)
	var a Account
	a.Freeze()
	if !a.Frozen() {
		t.Fatal("a frozen account is not frozen")
	}
}
