// Command shinsoku is the former name of vtc, kept as an alias for one release; it runs the same program.
package main

import (
	"os"

	"github.com/versatile-sh/vtc/app"
)

func main() {
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}
