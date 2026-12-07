// Command gate runs a project's check as parallel steps, records every step and proves parity with a serial run.
package main

import (
	"os"

	"github.com/versatile-sh/gate-engine/app"
)

func main() {
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}
