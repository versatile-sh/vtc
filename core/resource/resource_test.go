package resource_test

import (
	"testing"

	"github.com/versatile-sh/shinsoku/core/resource"
	"github.com/versatile-sh/shinsoku/schema"
)

func run(steps ...schema.StepRun) schema.Report { return schema.Report{Steps: steps} }

func step(id string, wall, cpu, rss int64) schema.StepRun {
	return schema.StepRun{ID: id, Status: schema.StatusPassed, WallMS: wall, UserCPUMS: cpu, PeakRSSKiB: rss}
}

func TestEstimates(t *testing.T) {
	t.Run("a step with no record is unknown", func(t *testing.T) {
		if _, ok := resource.Estimates(nil)["test"]; ok {
			t.Fatal("estimate without a record")
		}
	})
	t.Run("one run gives its cores and memory", func(t *testing.T) {
		got := resource.Estimates([]schema.Report{run(step("test", 1000, 2500, 400))})["test"]
		if got.CPUs != 2.5 || got.MemKiB != 400 {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("the p75 of the last five passed runs", func(t *testing.T) {
		var runs []schema.Report
		for _, rss := range []int64{9000, 100, 200, 300, 400, 500} {
			runs = append(runs, run(step("test", 1000, rss, rss)))
		}
		got := resource.Estimates(runs)["test"]
		if got.MemKiB != 400 || got.CPUs != 0.4 {
			t.Fatalf("got %+v, want the p75 of 100..500: mem 400 cpus 0.4", got)
		}
	})
	t.Run("failed, reused and unmeasured steps are ignored", func(t *testing.T) {
		failed := step("test", 1000, 8000, 800)
		failed.Status = schema.StatusFailed
		reused := step("test", 1000, 8000, 800)
		reused.ReusedFrom = "old"
		got := resource.Estimates([]schema.Report{run(step("test", 1000, 1000, 100), failed, reused, step("test", 0, 5, 5))})["test"]
		if got.CPUs != 1 || got.MemKiB != 100 {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("system time counts as CPU", func(t *testing.T) {
		s := step("test", 1000, 500, 1)
		s.SystemCPUMS = 500
		if got := resource.Estimates([]schema.Report{run(s)})["test"]; got.CPUs != 1 {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestParseBudget(t *testing.T) {
	for text, want := range map[string]float64{"4": 4, "3.5": 3.5, "0": 0, " 2 ": 2} {
		if got, err := resource.ParseCPUs(text); err != nil || got != want {
			t.Errorf("ParseCPUs(%q) = %v, %v; want %v", text, got, err, want)
		}
	}
	for _, text := range []string{"", "-1", "x", "NaN", "Inf"} {
		if _, err := resource.ParseCPUs(text); err == nil {
			t.Errorf("ParseCPUs(%q) took a bad value", text)
		}
	}
	for text, want := range map[string]int64{"512M": 512 << 10, "2GiB": 2 << 20, "4096": 4, "1": 1, "0": 0, "0G": 0, "1T": 1 << 30} {
		if got, err := resource.ParseMem(text); err != nil || got != want {
			t.Errorf("ParseMem(%q) = %v, %v; want %v", text, got, err, want)
		}
	}
	for _, text := range []string{"", "-1G", "lots", "4X", "NaNG"} {
		if _, err := resource.ParseMem(text); err == nil {
			t.Errorf("ParseMem(%q) took a bad value", text)
		}
	}
}
