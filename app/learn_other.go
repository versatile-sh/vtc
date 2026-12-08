//go:build !unix

package app

import "os"

func detach(*os.ProcAttr) {}
