//go:build windows

package app_test

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv(fakeNpxEnv) == "1" {
		os.Exit(fakeNpx(os.Args[1:]))
	}
	runAsShinsoku()
	os.Exit(m.Run())
}
