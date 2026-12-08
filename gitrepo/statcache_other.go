//go:build !linux

package gitrepo

import (
	"os"
	"time"
)

type stamp struct{}

func stampOf(string, os.FileInfo) (stamp, bool) { return stamp{}, false }

func remembered(string, stamp, time.Time) ([]byte, bool) { return nil, false }

func remember(string, stamp, []byte) {}
