package pkgc

import (
	"example.com/vtc/coverfixture/pkga"
	"example.com/vtc/coverfixture/pkgb"
)

func Both() int { return pkga.Hit(1) + pkgb.OnlyB("z") }

func UnusedBranch(v int) int {
	if v < 0 {
		return -1
	}
	if v == 0 {
		return 0
	}
	return v
}
