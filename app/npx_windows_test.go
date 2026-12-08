//go:build windows

package app_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "go-test" || os.Args[1] == "go-keep") {
		environ := os.Environ()
		cwd, _ := os.Getwd()
		env := app.Env{Now: time.Now, Dir: cwd, Environ: environ, CPUs: 4, Registry: app.DefaultRegistry(environ)}
		os.Exit(app.Run(context.Background(), env, os.Args[1:], os.Stdout, os.Stderr))
	}
	if os.Getenv(fakeNpxEnv) == "1" {
		os.Exit(fakeNpx(os.Args[1:]))
	}
	os.Exit(m.Run())
}
