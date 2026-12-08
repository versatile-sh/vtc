package tooladmit

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const watchEvery = 20 * time.Millisecond

func watch(pid int, done <-chan struct{}) int64 {
	path := "/proc/" + strconv.Itoa(pid) + "/status"
	tick := time.NewTicker(watchEvery)
	defer tick.Stop()
	var peak int64
	for {
		peak = max(peak, highWater(path))
		select {
		case <-done:
			return peak
		case <-tick.C:
		}
	}
}

func highWater(path string) int64 {
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return 0
	}
	_, rest, ok := bytes.Cut(b, []byte("VmHWM:"))
	if !ok {
		return 0
	}
	line, _, _ := bytes.Cut(rest, []byte("\n"))
	kib, err := strconv.ParseInt(string(bytes.TrimSuffix(bytes.TrimSpace(line), []byte(" kB"))), 10, 64)
	if err != nil {
		return 0
	}
	return kib
}
