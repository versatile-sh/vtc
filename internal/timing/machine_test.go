package timing

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestPlacesCountWaitingPackagesInFullAndComputingOnesByTheirCores(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	for _, c := range []struct {
		name     string
		machines []Machine
		want     float64
		ok       bool
	}{
		{name: "no record"},
		{"waiting", []Machine{{Cores: 4, SideBySide: 8, TestsMS: 30000, CPUMS: 3000, At: at, Gen: 1}}, 8, true},
		{"computing on one core each", []Machine{{Cores: 4, SideBySide: 8, TestsMS: 30000, CPUMS: 30000, At: at, Gen: 1}}, 4, true},
		{"computing on many cores", []Machine{{Cores: 4, SideBySide: 8, TestsMS: 3000, CPUMS: 30000, At: at, Gen: 1}}, 1, true},
		{"no CPU measured", []Machine{{Cores: 4, SideBySide: 8, TestsMS: 3000, At: at, Gen: 1}}, 8, true},
		{"the newest plan counts, over all its shards", []Machine{
			{Cores: 4, SideBySide: 8, TestsMS: 100, CPUMS: 100000, At: at, Gen: 1},
			{Cores: 4, SideBySide: 8, TestsMS: 20000, CPUMS: 10000, At: at, Gen: 2},
			{Cores: 4, SideBySide: 8, TestsMS: 10000, CPUMS: 10000, At: at, Gen: 2}}, 6, true},
		{"the smallest machine counts", []Machine{
			{Cores: 4, SideBySide: 8, TestsMS: 20000, CPUMS: 100, At: at, Gen: 2},
			{Cores: 2, SideBySide: 4, TestsMS: 20000, CPUMS: 100, At: at, Gen: 2}}, 4, true},
		{"nonsense is left out", []Machine{{Cores: 0, SideBySide: 8, TestsMS: 1, At: at}, {Cores: 2, SideBySide: 4, TestsMS: 0, At: at}}, 0, false},
	} {
		if got, ok := (File{Machines: c.machines}).Places(); got != c.want || ok != c.ok {
			t.Errorf("%s: %v %v, want %v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestMachinesMergeInAnyOrderAndKeepOnlyTheNewestPlan(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	file := func(ms ...Machine) File { return File{Schema: Schema, Keep: DefaultKeep, Machines: ms} }
	old := Machine{Cores: 2, SideBySide: 4, TestsMS: 5, CPUMS: 5, At: at.Add(time.Hour), Gen: 1}
	one := Machine{Cores: 4, SideBySide: 8, TestsMS: 10, CPUMS: 5, At: at, Gen: 2}
	two := Machine{Cores: 4, SideBySide: 8, TestsMS: 20, CPUMS: 5, At: at.Add(time.Second), Gen: 2}
	a, err := MergeFiles(file(old), file(one), file(two), file(one))
	if err != nil {
		t.Fatal(err)
	}
	b, err := MergeFiles(file(two), file(one), file(old))
	if err != nil {
		t.Fatal(err)
	}
	if want := []Machine{one, two}; !reflect.DeepEqual(a.Machines, want) || !reflect.DeepEqual(b.Machines, want) {
		t.Fatalf("merged %+v and %+v, want %+v", a.Machines, b.Machines, want)
	}
	path := filepath.Join(t.TempDir(), "times.json")
	if err := Write(path, a); err != nil {
		t.Fatal(err)
	}
	read, err := Read(path)
	if err != nil || !reflect.DeepEqual(read.Machines, a.Machines) {
		t.Fatalf("read %+v, %v", read.Machines, err)
	}
}
