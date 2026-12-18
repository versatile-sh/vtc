//go:build windows

package app_test

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	_ = os.Unsetenv("VTC_PLAN_RUN")
	if os.Getenv(fakeNpxEnv) == "1" {
		os.Exit(fakeNpx(os.Args[1:]))
	}
	runAsVtc()
	os.Exit(m.Run())
}
