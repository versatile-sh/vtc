package vxengine

import (
	"context"
	"io"
)

func SetAppTest(f func(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) int) func() {
	prev := appTest
	appTest = f
	return func() { appTest = prev }
}
