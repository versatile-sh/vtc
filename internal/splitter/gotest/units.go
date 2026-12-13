package gotest

import (
	"slices"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

func units(sh gotest.Shard) []string {
	return slices.Clone(sh.Packages)
}
