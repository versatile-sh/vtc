//go:build !linux

package gitrepo

import (
	"os"
	"time"
)

type stamp struct{ mtime, ctime int64 }

func stampOf(string, os.FileInfo) (stamp, bool) { return stamp{}, false }

func remembered(string, stamp) ([]byte, bool) { return nil, false }

func remember(string, stamp, []byte, time.Time) {}

func loadHashes(string, string) {}

func saveHashes(string, string, []string, time.Time) {}
