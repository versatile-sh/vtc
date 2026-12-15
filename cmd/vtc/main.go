// Command vtc runs a project's check as parallel steps, records every step and proves parity with a serial run.
package main

import (
	"os"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vxc/test/spawntrace"
)

func main() {
	spawntrace.Serve(os.Args)
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}
