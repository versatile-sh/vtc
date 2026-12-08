package app

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/port"
)

func TestRunFlagsMapToOneSpec(t *testing.T) {
	const cpus = 8
	base := runOptions{jobs: 4, executor: "local"}
	with := func(edit func(*runOptions)) runOptions {
		o := base
		edit(&o)
		return o
	}
	cases := map[string]struct {
		args []string
		want runOptions
	}{
		"no flags":                 {nil, base},
		"tasks":                    {[]string{"lint", "test"}, with(func(o *runOptions) { o.tasks = []string{"lint", "test"} })},
		"filter repeats":           {[]string{"--filter=./core/...", "--filter", "example.com/m/x"}, with(func(o *runOptions) { o.filters = []string{"./core/...", "example.com/m/x"} })},
		"affected":                 {[]string{"--affected"}, with(func(o *runOptions) { o.affected = true })},
		"affected with base":       {[]string{"--affected", "--base", "origin/main"}, with(func(o *runOptions) { o.affected, o.base = true, "origin/main" })},
		"since is affected + base": {[]string{"--since", "main"}, with(func(o *runOptions) { o.affected, o.base = true, "main" })},
		"force":                    {[]string{"--force"}, with(func(o *runOptions) { o.force = true })},
		"force-selection":          {[]string{"--affected", "--force-selection"}, with(func(o *runOptions) { o.affected, o.forceSelection = true, true })},
		"concurrency":              {[]string{"--concurrency", "3"}, with(func(o *runOptions) { o.jobs = 3 })},
		"concurrency percent":      {[]string{"--concurrency=25%"}, with(func(o *runOptions) { o.jobs = 2 })},
		"concurrency 1":            {[]string{"--concurrency", "1"}, with(func(o *runOptions) { o.jobs = 1 })},
		"jobs alias":               {[]string{"--jobs", "6"}, with(func(o *runOptions) { o.jobs = 6 })},
		"cpus":                     {[]string{"--cpus", "3.5"}, with(func(o *runOptions) { o.cpus = new(3.5) })},
		"cpus 0 is no limit":       {[]string{"--cpus=0"}, with(func(o *runOptions) { o.cpus = new(0.0) })},
		"mem megabytes":            {[]string{"--mem", "512M"}, with(func(o *runOptions) { o.memKiB = new(int64(512 << 10)) })},
		"mem gibibytes":            {[]string{"--mem=2GiB"}, with(func(o *runOptions) { o.memKiB = new(int64(2 << 20)) })},
		"mem bytes":                {[]string{"--mem", "4096"}, with(func(o *runOptions) { o.memKiB = new(int64(4)) })},
		"mem 0 is no limit":        {[]string{"--mem", "0"}, with(func(o *runOptions) { o.memKiB = new(int64(0)) })},
		"serial":                   {[]string{"--serial"}, with(func(o *runOptions) { o.serial = true })},
		"cwd":                      {[]string{"--cwd", "sub"}, with(func(o *runOptions) { o.cwd = "sub" })},
		"gate":                     {[]string{"--gate", "ci"}, with(func(o *runOptions) { o.gate = "ci" })},
		"kept flags": {[]string{"--label", "x", "--allow-dirty", "--keep-tmp", "--json", "--executor", "e"}, with(func(o *runOptions) {
			o.label, o.allowDirty, o.keepTmp, o.asJSON, o.executor = "x", true, true, true, "e"
		})},
		"flags after steps": {[]string{"test", "--affected"}, with(func(o *runOptions) { o.tasks, o.affected = []string{"test"}, true })},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := parseRun(runCommand, c.args, cpus)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestRunFlagsThatCannotGoTogetherAreUsageErrors(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"force-selection alone": {[]string{"--force-selection"}, "--force-selection needs --affected"},
		"base alone":            {[]string{"--base", "main"}, "--base needs --affected"},
		"serial and affected":   {[]string{"--serial", "--affected"}, "takes no --affected"},
		"serial and filter":     {[]string{"--serial", "--filter", "./..."}, "takes no --filter"},
		"bad concurrency":       {[]string{"--concurrency", "0"}, `--concurrency "0"`},
		"bad percent":           {[]string{"--concurrency", "x%"}, "a percentage must be above 0"},
		"bad cpus":              {[]string{"--cpus", "-1"}, `--cpus "-1"`},
		"bad mem":               {[]string{"--mem", "lots"}, `--mem "lots"`},
		"negative mem":          {[]string{"--mem", "-1G"}, `--mem "-1G"`},
		"unknown flag":          {[]string{"--parallel"}, "see shinsoku run --help"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := parseRun(runCommand, c.args, 8)
			var u usageError
			if !errors.As(err, &u) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want a usage error with %q", err, c.want)
			}
		})
	}
}

func TestPlanTakesTheSharedFlagsOnly(t *testing.T) {
	got, err := parseRun(planCommand, []string{"--affected", "--json", "--gate", "ci"}, 8)
	if err != nil || !got.plan || !got.affected || !got.asJSON || got.gate != "ci" {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, flag := range []string{"--cpus=1", "--label=x", "--keep-tmp"} {
		if _, err := parseRun(planCommand, []string{flag}, 8); err == nil {
			t.Errorf("plan accepted %s", flag)
		}
	}
}

func TestCombineKeepsTheFilterWhenTheSelectionAgreesWithNone(t *testing.T) {
	g := testGate("a", "b", "c")
	got := combine(map[string][]string{"a": {"p1", "p2"}, "b": {"p3"}}, map[string][]string{"a": {"p2", "p9"}, "b": {"p4"}, "c": {"p5"}}, g)
	want := map[string][]string{"a": {"p2"}, "b": {"p4"}, "c": {"p5"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

func testGate(ids ...string) port.Gate {
	g := port.Gate{Name: "check"}
	for _, id := range ids {
		g.Steps = append(g.Steps, port.Step{ID: id, Run: []string{"true"}})
	}
	return g
}
