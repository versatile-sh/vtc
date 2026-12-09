package app

import (
	"strconv"
	"strings"

	"github.com/versatile-sh/shinsoku/core/resource"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

const budgetRuns = 32

func runBudget(env Env, cfg port.Config, o runOptions) (float64, int64, error) {
	machineCPUs, machineMem := machineBudget(env.probes(), env.CPUs)
	cpus, mem := machineCPUs, machineMem
	if cfg.Budget.CPUs != "" {
		n, err := resource.ParseCPUs(cfg.Budget.CPUs)
		if err != nil {
			return 0, 0, badUsage("budget.cpus " + err.Error())
		}
		cpus = n
	}
	if cfg.Budget.Mem != "" {
		n, err := resource.ParseMem(cfg.Budget.Mem)
		if err != nil {
			return 0, 0, badUsage("budget.mem " + err.Error())
		}
		mem = n
	}
	if o.cpus != nil {
		cpus = *o.cpus
	}
	if o.memKiB != nil {
		mem = *o.memKiB
	}
	return cpus, mem, nil
}

func machineBudget(p Probes, cpus int) (float64, int64) {
	cores := float64(max(0, cpus))
	if quota, period := cgroupCPU(p); quota > 0 && (cores == 0 || float64(quota)/float64(period) < cores) {
		cores = float64(quota) / float64(period)
	}
	mem := memAvailableKiB(p)
	if limit := cgroupMemory(p); limit > 0 {
		left := max(0, limit-cgroupMemoryUsed(p)) / 1024
		if mem <= 0 || left < mem {
			mem = left
		}
	}
	return cores, mem
}

func memAvailableKiB(p Probes) int64 {
	data, err := p.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "MemAvailable:" && f[2] == "kB" {
			n, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil || n < 0 {
				return 0
			}
			return n
		}
	}
	return 0
}

func cgroupMemoryUsed(p Probes) int64 {
	data, err := p.ReadFile("/sys/fs/cgroup/memory.current")
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return max(0, n-cgroupInactiveFile(p))
}

func cgroupInactiveFile(p Probes) int64 {
	data, err := p.ReadFile("/sys/fs/cgroup/memory.stat")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "inactive_file" {
			n, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil || n < 0 {
				return 0
			}
			return n
		}
	}
	return 0
}

func gateRuns(env Env, gate string) []schema.Report {
	runs, _ := env.store().Recent(budgetRuns, func(r schema.Report) bool { return r.Gate == gate })
	return runs
}
