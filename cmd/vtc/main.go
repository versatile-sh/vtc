// Command vtc runs a project's check as parallel steps, records every step and proves parity with a serial run.
package main

import (
	"os"

	"github.com/versatile-sh/vtc/app"
	engine "github.com/versatile-sh/vxc/test/app"
)

func main() {
	if handled, code := engine.Serve(os.Args, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}
