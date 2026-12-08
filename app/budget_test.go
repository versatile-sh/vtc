package app

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func TestBudgetEstimatesComeFromTheRunsOfTheSameGate(t *testing.T) {
	env := Env{Dir: t.TempDir()}
	store := env.store()
	for gate, rss := range map[string]int64{"check": 2048, "other": 9999} {
		dir, err := store.Create(gate)
		if err != nil {
			t.Fatal(err)
		}
		step := schema.StepRun{ID: "test", Status: schema.StatusPassed, WallMS: 1000, UserCPUMS: 3000, PeakRSSKiB: rss}
		if err := store.Save(dir, schema.Report{Gate: gate, Steps: []schema.StepRun{step}}); err != nil {
			t.Fatal(err)
		}
	}
	b := resourceBudget(env, "check", runSpec{cpus: 8, memKiB: 4096})
	got, ok := b.Estimate("test")
	if !ok || got.CPUs != 3 || got.MemKiB != 2048 {
		t.Fatalf("got %+v ok=%t", got, ok)
	}
	if _, ok := b.Estimate("lint"); ok {
		t.Fatal("estimate for a step with no record")
	}
}

func TestBudgetIsOffWithoutLimitsAndInSerial(t *testing.T) {
	env := Env{Dir: t.TempDir()}
	if b := resourceBudget(env, "check", runSpec{}); b.Estimate != nil {
		t.Error("budget on with no limit")
	}
	if b := resourceBudget(env, "check", runSpec{cpus: 8, serial: true}); b.Estimate != nil {
		t.Error("budget on in serial")
	}
}

func machine(files map[string]string) *Probes {
	return &Probes{ReadFile: func(path string) ([]byte, error) {
		if s, ok := files[path]; ok {
			return []byte(s), nil
		}
		return nil, os.ErrNotExist
	}}
}

const meminfo = "MemTotal:       16000000 kB\nMemFree:         1000000 kB\nMemAvailable:    8000000 kB\n"

func TestMachineBudget(t *testing.T) {
	cases := map[string]struct {
		files map[string]string
		cpus  int
		want  [2]float64
	}{
		"cores and available memory":                   {map[string]string{"/proc/meminfo": meminfo}, 8, [2]float64{8, 8000000}},
		"a CPU quota under the cores":                  {map[string]string{"/sys/fs/cgroup/cpu.max": "250000 100000\n"}, 8, [2]float64{2.5, 0}},
		"a CPU quota above the cores":                  {map[string]string{"/sys/fs/cgroup/cpu.max": "1600000 100000\n"}, 8, [2]float64{8, 0}},
		"no quota":                                     {map[string]string{"/sys/fs/cgroup/cpu.max": "max 100000\n"}, 4, [2]float64{4, 0}},
		"page cache under a limit is reclaimable":      {map[string]string{"/proc/meminfo": meminfo, "/sys/fs/cgroup/memory.max": "4294967296\n", "/sys/fs/cgroup/memory.current": "4026531840\n", "/sys/fs/cgroup/memory.stat": "anon 805306368\nfile 3221225472\nactive_file 0\ninactive_file 3221225472\n"}, 4, [2]float64{4, 3407872}},
		"no memory.stat counts the cache as used":      {map[string]string{"/proc/meminfo": meminfo, "/sys/fs/cgroup/memory.max": "4294967296\n", "/sys/fs/cgroup/memory.current": "4026531840\n"}, 4, [2]float64{4, 262144}},
		"inactive_file above current leaves the limit": {map[string]string{"/sys/fs/cgroup/memory.max": "2147483648\n", "/sys/fs/cgroup/memory.current": "1073741824\n", "/sys/fs/cgroup/memory.stat": "inactive_file 2147483648\n"}, 4, [2]float64{4, 2 << 20}},
		"a memory limit leaves less":                   {map[string]string{"/proc/meminfo": meminfo, "/sys/fs/cgroup/memory.max": "4294967296\n", "/sys/fs/cgroup/memory.current": "1073741824\n"}, 4, [2]float64{4, 3 << 20}},
		"a memory limit leaves more":                   {map[string]string{"/proc/meminfo": meminfo, "/sys/fs/cgroup/memory.max": "68719476736\n"}, 4, [2]float64{4, 8000000}},
		"a memory limit and no meminfo":                {map[string]string{"/sys/fs/cgroup/memory.max": "2147483648\n"}, 4, [2]float64{4, 2 << 20}},
		"nothing readable":                             {nil, 0, [2]float64{0, 0}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cpus, mem := machineBudget(*machine(c.files), c.cpus)
			if cpus != c.want[0] || float64(mem) != c.want[1] {
				t.Fatalf("got %v cores, %d KiB; want %v, %v", cpus, mem, c.want[0], c.want[1])
			}
		})
	}
}

func TestRunBudgetFlagOverConfigOverMachine(t *testing.T) {
	env := Env{CPUs: 8, Probes: machine(map[string]string{"/proc/meminfo": meminfo})}
	cases := map[string]struct {
		cfg     port.Budget
		cpus    *float64
		mem     *int64
		wantCPU float64
		wantMem int64
	}{
		"the machine by default":       {port.Budget{}, nil, nil, 8, 8000000},
		"the file over the machine":    {port.Budget{CPUs: "3", Mem: "1G"}, nil, nil, 3, 1 << 20},
		"0 in the file turns it off":   {port.Budget{CPUs: "0", Mem: "0"}, nil, nil, 0, 0},
		"a flag over the file":         {port.Budget{CPUs: "3", Mem: "1G"}, new(2.0), new(int64(512)), 2, 512},
		"a flag 0 turns it off":        {port.Budget{}, new(0.0), new(int64(0)), 0, 0},
		"one flag keeps the other key": {port.Budget{Mem: "2G"}, new(6.0), nil, 6, 2 << 20},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cpus, mem, err := runBudget(env, port.Config{Budget: c.cfg}, runOptions{cpus: c.cpus, memKiB: c.mem})
			if err != nil || cpus != c.wantCPU || mem != c.wantMem {
				t.Fatalf("got %v cores, %d KiB, %v; want %v, %d", cpus, mem, err, c.wantCPU, c.wantMem)
			}
		})
	}
}

func TestBudgetReadsOnlyTheNewestRunsOfTheGate(t *testing.T) {
	env := Env{Dir: t.TempDir()}
	store := env.store()
	for i := range budgetRuns + 3 {
		dir, err := store.Create(fmt.Sprintf("20260101T%06dZ-x-parallel", i))
		if err != nil {
			t.Fatal(err)
		}
		rss := int64(100)
		if i < 3 {
			rss = 9000
		}
		step := schema.StepRun{ID: "test", Status: schema.StatusPassed, WallMS: 1000, UserCPUMS: 1000, PeakRSSKiB: rss}
		if err := store.Save(dir, schema.Report{Gate: "check", Start: time.Unix(int64(i), 0), Steps: []schema.StepRun{step}}); err != nil {
			t.Fatal(err)
		}
	}
	if runs := gateRuns(env, "check"); len(runs) != budgetRuns || runs[0].Start.Unix() != 3 {
		t.Fatalf("read %d runs starting at %v, want the newest %d", len(runs), runs[0].Start.Unix(), budgetRuns)
	}
	if got, _ := resourceBudget(env, "check", runSpec{memKiB: 1 << 20}).Estimate("test"); got.MemKiB != 100 {
		t.Fatalf("estimate %+v read runs older than the newest %d", got, budgetRuns)
	}
}
