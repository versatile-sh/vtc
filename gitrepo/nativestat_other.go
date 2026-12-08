//go:build !linux

package gitrepo

import (
	"errors"
	"io/fs"
	"time"
)

const statSupported = false

var errNotDir = errors.New("not a directory")

type rawStatT struct{}

func rawStat(fs.FileInfo) (rawStatT, bool) { return rawStatT{}, false }

func (rawStatT) matches(indexEntry) bool { return false }

func (rawStatT) mtimeTime() time.Time { return time.Time{} }

func (rawStatT) ctimeTime() time.Time { return time.Time{} }

func deviceOf(string) (uint64, bool) { return 0, false }

func ownedByMe(string) bool { return false }
