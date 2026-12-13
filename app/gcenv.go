package app

import (
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
)

const gcArmVar = "VTC_EXP_GC"

func gcArm(environ []string) (string, []string) {
	arm, rest := takeEnv(environ, gcArmVar)
	return arm, rest
}

func userSetGC(environ []string) bool {
	for _, kv := range environ {
		if strings.HasPrefix(kv, "GOGC=") || strings.HasPrefix(kv, "GOMEMLIMIT=") {
			return true
		}
	}
	return false
}

func memoryBytes() uint64 {
	total := uint64(0)
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
				if kb, err := strconv.ParseUint(strings.Fields(rest)[0], 10, 64); err == nil {
					total = kb * 1024
				}
			}
		}
	}
	if data, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err == nil && v > 0 && (total == 0 || v < total) {
			total = v
		}
	}
	return total
}

func gcSpawned(environ []string, arm string) []string {
	if userSetGC(environ) {
		return environ
	}
	switch arm {
	case "b":
		return append(environ, "GOGC=200")
	case "c":
		ram := memoryBytes()
		if ram == 0 {
			return environ
		}
		per := ram * 6 / 10 / uint64(2*runtime.NumCPU())
		return append(environ, "GOGC=off", "GOMEMLIMIT="+strconv.FormatUint(per, 10))
	}
	return environ
}

func gcSelf(environ []string, arm string) {
	if arm != "d" || userSetGC(environ) || userSetGC(os.Environ()) {
		return
	}
	ram := memoryBytes()
	if ram == 0 {
		return
	}
	debug.SetGCPercent(-1)
	debug.SetMemoryLimit(int64(ram / 4))
}
