package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"time"
)

func startProfiles(environ []string) func() {
	dir, _ := lookupEnv(environ, "VTC_PPROF")
	if dir == "" {
		return func() {}
	}
	if os.MkdirAll(dir, 0o750) != nil {
		return func() {}
	}
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.Itoa(os.Getpid())
	cpu, err := os.Create(filepath.Clean(filepath.Join(dir, "cpu-"+stamp+".pprof")))
	if err != nil {
		return func() {}
	}
	runtime.MemProfileRate = 1
	runtime.SetCPUProfileRate(4000)
	if pprof.StartCPUProfile(cpu) != nil {
		cpu.Close()
		return func() {}
	}
	return func() {
		pprof.StopCPUProfile()
		cpu.Close()
		if heap, err := os.Create(filepath.Clean(filepath.Join(dir, "allocs-"+stamp+".pprof"))); err == nil {
			if err := pprof.Lookup("allocs").WriteTo(heap, 0); err != nil {
				fmt.Fprintln(os.Stderr, "shinsoku: VTC_PPROF:", err)
			}
			heap.Close()
		}
	}
}
