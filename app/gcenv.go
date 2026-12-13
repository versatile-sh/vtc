package app

import (
	"os"
	"runtime"
	"runtime/debug"
	"slices"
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
		ram := memoryBytes()
		if ram == 0 {
			return environ
		}
		per := ram * 6 / 10 / uint64(2*runtime.NumCPU())
		return append(environ, "GOGC=200", "GOMEMLIMIT="+strconv.FormatUint(per, 10))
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

func expArgs(environ []string, args []string) []string {
	factor, _ := lookupEnv(environ, "VTC_EXP_PFACTOR")
	cpu, _ := lookupEnv(environ, "VTC_EXP_CPU")
	if factor == "" && cpu == "" {
		return args
	}
	out := slices.DeleteFunc(slices.Clone(args), func(w string) bool { return false })
	for i, w := range out {
		if v, ok := strings.CutPrefix(w, "-p="); ok {
			out[i] = "-p"
			out = slices.Insert(out, i+1, v)
			break
		}
	}
	p := 0
	for i := 0; i < len(out)-1; i++ {
		if out[i] == "-p" {
			p, _ = strconv.Atoi(out[i+1])
		}
	}
	if f, err := strconv.Atoi(factor); err == nil && f > 0 {
		p = f * runtime.GOMAXPROCS(0)
		replaced := false
		for i := 0; i < len(out)-1; i++ {
			if out[i] == "-p" {
				out[i+1] = strconv.Itoa(p)
				replaced = true
			}
		}
		if !replaced {
			out = append([]string{"-p", strconv.Itoa(p)}, out...)
		}
	}
	if cpu == "auto" && !slices.Contains(out, "-cpu") {
		conc := p
		if conc == 0 {
			conc = runtime.GOMAXPROCS(0)
		}
		out = append([]string{"-cpu", strconv.Itoa(max(1, runtime.NumCPU()/conc))}, out...)
	}
	return out
}
