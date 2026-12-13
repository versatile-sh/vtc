package pkgb

import "example.com/shinsoku/coverfixture/pkga"

func Via() int { return pkga.Hit(4) + pkga.OnlyA() }

func OnlyB(s string) int {
	if s == "" {
		return 0
	}
	return len(s)
}

func SameLine(a, b bool) int {
	if a {
		return 1
	}
	if b {
		return 2
	}
	return 0
}
