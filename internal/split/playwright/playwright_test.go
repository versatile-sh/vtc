package playwright_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/balance"
	"github.com/versatile-sh/vtc/internal/split/partition"
	"github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/timing"
)

func TestIDShape(t *testing.T) {
	id, err := playwright.ID("alpha", "a.spec.ts", 6, "math"+sep+"multiplies")
	if err != nil {
		t.Fatal(err)
	}
	if want := "alpha" + sep + "a.spec.ts:6" + sep + "math" + sep + "multiplies"; id != want {
		t.Fatalf("id %q", id)
	}
	if _, err := playwright.ID("a"+sep+"b", "a.spec.ts", 1, "adds"); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("separator in project: %v", err)
	}
	if _, err := playwright.ID("alpha", "a.spec.ts", 0, "adds"); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("line: %v", err)
	}
}

func TestListReadsARealListingWithTwoProjects(t *testing.T) {
	l := serialListing(t)
	if len(l.Tests) != 20 {
		t.Fatalf("tests %d", len(l.Tests))
	}
	pays := find(t, l, "beta", "serial.spec.ts", "checkout flow"+sep+`pays [card] "now"`)
	if pays.ID != "beta"+sep+"serial.spec.ts:5"+sep+"checkout flow"+sep+`pays [card] "now"` {
		t.Fatalf("id %q", pays.ID)
	}
	adds := find(t, l, "alpha", "a.spec.ts", "adds")
	if adds.Line != 3 || adds.Group != "" {
		t.Fatalf("adds %+v", adds)
	}
}

func TestListFindsSerialGroupsFromTheSources(t *testing.T) {
	l := serialListing(t)
	checkout := find(t, l, "alpha", "serial.spec.ts", "checkout flow"+sep+"adds item")
	pays := find(t, l, "alpha", "serial.spec.ts", "checkout flow"+sep+`pays [card] "now"`)
	first := find(t, l, "alpha", "serial.spec.ts", "configured"+sep+"first")
	second := find(t, l, "alpha", "serial.spec.ts", "configured"+sep+"second")
	free := find(t, l, "alpha", "serial.spec.ts", "plain"+sep+"free one")
	if checkout.Group == "" || checkout.Group != pays.Group {
		t.Fatalf("describe.serial group %q vs %q", checkout.Group, pays.Group)
	}
	if first.Group == "" || first.Group != second.Group || first.Group == checkout.Group {
		t.Fatalf("configured serial group %q %q", first.Group, second.Group)
	}
	if free.Group != "" {
		t.Fatalf("plain describe grouped: %q", free.Group)
	}
	beta := find(t, l, "beta", "serial.spec.ts", "checkout flow"+sep+"adds item")
	if beta.Group == checkout.Group {
		t.Fatal("two projects share a group")
	}
}

func TestSerialDetectionReadsCodeNotCommentsOrStrings(t *testing.T) {
	list := `{"suites":[{"title":"x.spec.ts","file":"x.spec.ts","specs":[],"suites":[
	  {"title":"one","line":4,"column":6,"specs":[{"title":"a","file":"x.spec.ts","line":5,"column":7,"tests":[{"projectName":"p","results":[]}]}]},
	  {"title":"two","line":8,"column":6,"specs":[{"title":"b","file":"x.spec.ts","line":9,"column":7,"tests":[{"projectName":"p","results":[]}]}]},
	  {"title":"three","line":12,"column":6,"specs":[{"title":"c","file":"x.spec.ts","line":14,"column":7,"tests":[{"projectName":"p","results":[]}]}]}
	]}]}`
	src := "import { test } from '@playwright/test';\n" +
		"// test.describe.configure({ mode: 'serial' });\n" +
		"const note = \"test.describe.serial(\";\n" +
		"test.describe('one', () => {\n" +
		"  test('a', async () => { const s = \"{\"; });\n" +
		"});\n" +
		"\n" +
		"test.describe('two', () => {\n" +
		"  test('b', async () => {});\n" +
		"});\n" +
		"\n" +
		"test.describe('three', () => {\n" +
		"  test.describe.configure({ mode: 'serial' });\n" +
		"  test('c', async () => {});\n" +
		"});\n"
	pw, err := playwright.New(fakeRunner{list: list})
	if err != nil {
		t.Fatal(err)
	}
	pw = pw.WithSources(func(string) ([]byte, error) { return []byte(src), nil })
	l, err := pw.List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, test := range l.Tests {
		got[test.Title] = test.Group != ""
	}
	if got["one"+sep+"a"] || got["two"+sep+"b"] || !got["three"+sep+"c"] {
		t.Fatalf("groups %v", got)
	}
}

func TestSerialDetectionTreatsAFileLevelConfigureAsOneGroup(t *testing.T) {
	list := `{"suites":[{"title":"x.spec.ts","file":"x.spec.ts","specs":[
	  {"title":"a","file":"x.spec.ts","line":4,"column":1,"tests":[{"projectName":"p","results":[]}]},
	  {"title":"b","file":"x.spec.ts","line":5,"column":1,"tests":[{"projectName":"p","results":[]}]}]}]}`
	src := "import { test } from '@playwright/test';\ntest.describe.configure({ mode: 'serial' });\n\ntest('a', async () => {});\ntest('b', async () => {});\n"
	pw, _ := playwright.New(fakeRunner{list: list})
	l, err := pw.WithSources(func(string) ([]byte, error) { return []byte(src), nil }).List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tests[0].Group == "" || l.Tests[0].Group != l.Tests[1].Group {
		t.Fatalf("groups %q %q", l.Tests[0].Group, l.Tests[1].Group)
	}
}

func TestSerialDetectionKeepsAFileWholeWhenItsSourceIsUnreadable(t *testing.T) {
	list := `{"suites":[{"title":"x.spec.ts","file":"x.spec.ts","specs":[
	  {"title":"a","file":"x.spec.ts","line":4,"column":1,"tests":[{"projectName":"p","results":[]}]},
	  {"title":"b","file":"x.spec.ts","line":5,"column":1,"tests":[{"projectName":"p","results":[]}]}]}]}`
	pw, _ := playwright.New(fakeRunner{list: list})
	missing := pw.WithSources(func(string) ([]byte, error) { return nil, os.ErrNotExist })
	l, err := missing.List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tests[0].Group == "" || l.Tests[0].Group != l.Tests[1].Group || len(l.Notes) != 1 {
		t.Fatalf("groups %q %q notes %q", l.Tests[0].Group, l.Tests[1].Group, l.Notes)
	}
	unbalanced := pw.WithSources(func(string) ([]byte, error) { return []byte("test('a', () => {"), nil })
	l, err = unbalanced.List(context.Background(), "/repo", nil)
	if err != nil || l.Tests[0].Group == "" {
		t.Fatalf("unbalanced %v %+v", err, l.Tests)
	}
}

func TestListFailsWhenASpecDoesNotLoad(t *testing.T) {
	raw := `{"suites":[],"errors":[{"message":"Error: Cannot find module './missing'"}]}`
	pw := newTests(t, raw, "Version 1.56.1")
	if _, err := pw.List(context.Background(), "/repo", nil); !errors.Is(err, playwright.ErrInvalidInput) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("load error: %v", err)
	}
}

func TestATestThatRepeatEachRunsTwiceIsPlannedOnceAndCheckedTwice(t *testing.T) {
	report := func(times int) []byte {
		spec := `{"title":"adds","file":"a.spec.ts","line":2,"tests":[{"projectName":"alpha","results":[{"status":"passed","duration":5}]}]}`
		return []byte(`{"suites":[{"title":"a.spec.ts","file":"a.spec.ts","specs":[` + strings.TrimSuffix(strings.Repeat(spec+",", times), ",") + `]}]}`)
	}
	l, err := newTests(t, string(report(2)), "Version 1.56.1").List(context.Background(), "/repo", nil)
	if err != nil || len(l.Tests) != 1 || l.Tests[0].Repeat != 2 {
		t.Fatalf("listing %+v, %v; want one test that runs twice", l.Tests, err)
	}
	p, err := playwright.Build(buildInput(l, timesAll(l, time.Second), 2))
	if err != nil || p.Mode != playwright.ModeList {
		t.Fatalf("mode %s, %v", p.Mode, err)
	}
	if len(p.Shards[0].Lines)+len(p.Shards[1].Lines) != 1 || max(p.Shards[0].Cost, p.Shards[1].Cost) != 2*time.Second {
		t.Fatalf("shards %+v, want one row that costs both runs", p.Shards)
	}
	for times, want := range map[int]string{1: "missing", 2: "", 3: "doubled"} {
		err := p.Check([][]byte{report(times)})
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%d runs: %v, want %q", times, err, want)
		}
	}
	if err := p.Check([][]byte{report(1), report(1)}); err != nil {
		t.Errorf("one run in each of Playwright's own shards: %v", err)
	}
}

func TestListPassesTheUsersArgumentsAndRefusesTheOnesAShardCannotHonour(t *testing.T) {
	var calls [][]string
	pw, _ := playwright.New(fakeRunner{list: fixture(t, "list-serial.json"), calls: &calls})
	if _, err := pw.List(context.Background(), "/repo", []string{"--project", "alpha", "-c", "e2e.config.ts", "--grep=@smoke"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"playwright", "test", "--list", "--reporter=json", "--project", "alpha", "-c", "e2e.config.ts", "--grep=@smoke"}
	got := slices.Clone(calls[0])
	if reporters, facts, ok := strings.Cut(got[3], ","); ok && filepath.Base(facts) == "facts.cjs" {
		got[3] = reporters
	}
	if !slices.Equal(got, want) {
		t.Fatalf("argv %q", calls[0])
	}
	for _, bad := range []string{"--shard=1/2", "--test-list", "--reporter=line", "--repeat-each=3", "--last-failed", "--only-changed", "-x", "--max-failures=1", "--list"} {
		if err := playwright.CheckArgs([]string{bad}); !errors.Is(err, playwright.ErrInvalidInput) {
			t.Fatalf("%s accepted: %v", bad, err)
		}
	}
	if err := playwright.CheckArgs([]string{"--workers=2", "--project", "x", "tests/a.spec.ts"}); err != nil {
		t.Fatal(err)
	}
}

func buildInput(l playwright.Listing, times playwright.Times, count int) playwright.Input {
	return playwright.Input{Listing: l, Times: times, Count: count, Mode: playwright.ModeList, Overhead: playwright.Overhead{}, Default: time.Second}
}

func TestBuildBalancesTheShardsByRecordedTimeWithPartition(t *testing.T) {
	l := serialListing(t)
	times := timesAll(l, 100*time.Millisecond)
	times[find(t, l, "alpha", "a.spec.ts", "adds").ID] = 3 * time.Second
	p, err := playwright.Build(buildInput(l, times, 3))
	if err != nil {
		t.Fatal(err)
	}
	if p.Mode != playwright.ModeList || p.Method != partition.MethodCKK || len(p.Shards) != 3 || p.Known != 20 {
		t.Fatalf("mode %s method %s shards %d known %d", p.Mode, p.Method, len(p.Shards), p.Known)
	}
	var all []string
	for _, s := range p.Shards {
		all = append(all, s.IDs...)
		if len(s.Lines) != len(s.IDs) {
			t.Fatalf("lines %d ids %d", len(s.Lines), len(s.IDs))
		}
	}
	slices.Sort(all)
	want := ids(l.Tests)
	slices.Sort(want)
	if !slices.Equal(all, want) {
		t.Fatal("a test is missing or doubled across the shards")
	}
	if p.Digest != l.Digest() {
		t.Fatal("digest not frozen")
	}
}

func TestBuildIsDeterministicWhateverTheListingOrder(t *testing.T) {
	l := serialListing(t)
	times := timesAll(l, 100*time.Millisecond)
	left, err := playwright.Build(buildInput(l, times, 4))
	if err != nil {
		t.Fatal(err)
	}
	rev := l
	rev.Tests = slices.Clone(l.Tests)
	slices.Reverse(rev.Tests)
	right, err := playwright.Build(buildInput(rev, times, 4))
	if err != nil {
		t.Fatal(err)
	}
	for i := range left.Shards {
		if !slices.Equal(left.Shards[i].IDs, right.Shards[i].IDs) || left.Shards[i].Cost != right.Shards[i].Cost {
			t.Fatalf("shard %d differs", i+1)
		}
	}
}

func TestBuildKeepsEverySerialGroupOnOneShard(t *testing.T) {
	l := serialListing(t)
	times := timesAll(l, time.Second)
	for count := 1; count <= 12; count++ {
		in := buildInput(l, times, count)
		in.Level = playwright.LevelTest
		p, err := playwright.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Shards) != count {
			t.Fatalf("count %d shards %d", count, len(p.Shards))
		}
		home := map[string]int{}
		for _, test := range p.Tests {
			if test.Group == "" {
				continue
			}
			at := shardOf(p, test.ID)
			if prev, ok := home[test.Group]; ok && prev != at {
				t.Fatalf("count %d: group split across shards %d and %d", count, prev, at)
			}
			home[test.Group] = at
		}
	}
}

func TestBuildCutsOnlyAFileHeavierThanAnEvenShare(t *testing.T) {
	l := parallelListing(t)
	times := timesAll(l, 10*time.Millisecond)
	for _, t2 := range l.Tests {
		if t2.File == "a.spec.ts" && t2.Project == "alpha" {
			times[t2.ID] = 5 * time.Second
		}
	}
	in := buildInput(l, times, 2)
	in.Overhead = playwright.Overhead{File: 100 * time.Millisecond}
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]map[int]bool{}
	for _, test := range p.Tests {
		key := test.Project + test.File
		if files[key] == nil {
			files[key] = map[int]bool{}
		}
		files[key][shardOf(p, test.ID)] = true
	}
	if len(files["alphaa.spec.ts"]) != 2 {
		t.Fatalf("the heavy file stayed whole: %v", files["alphaa.spec.ts"])
	}
	for key, at := range files {
		if key != "alphaa.spec.ts" && len(at) != 1 {
			t.Fatalf("%s was cut though it is light: %v", key, at)
		}
	}
	file := in
	file.Level = playwright.LevelFile
	whole, err := playwright.Build(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range whole.Tests {
		if test.File == "a.spec.ts" && test.Project == "alpha" && shardOf(whole, test.ID) != shardOf(whole, find(t, l, "alpha", "a.spec.ts", "adds").ID) {
			t.Fatal("level file cut a file")
		}
	}
}

func TestBuildLeavesAShardEmptyWhenItWouldNotShortenTheSlowest(t *testing.T) {
	l := parallelListing(t)
	times := timesAll(l, 100*time.Millisecond)
	times[find(t, l, "alpha", "a.spec.ts", "adds").ID] = 3 * time.Second
	p, err := playwright.Build(buildInput(l, times, 4))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 4 {
		t.Fatalf("shards %d", len(p.Shards))
	}
	busy := 0
	var slowest time.Duration
	for i, s := range p.Shards {
		if s.Index != i+1 || s.Count != 4 {
			t.Fatalf("shard %d is %d of %d", i+1, s.Index, s.Count)
		}
		if len(s.IDs) > 0 {
			busy++
		}
		slowest = max(slowest, s.Cost)
	}
	if busy != 2 || slowest != 3*time.Second {
		t.Fatalf("%d busy shards, slowest %s: one shard holds the 3s test, one the rest, and two more would not make it shorter", busy, slowest)
	}
}

func TestBuildKeepsEveryShardWhenDroppingOneRaisesTheSlowest(t *testing.T) {
	var tests []playwright.Test
	times := playwright.Times{}
	for i := range 20 {
		file := fmt.Sprintf("f%02d.spec.ts", i)
		id := fmt.Sprintf("p%sf%02d.spec.ts:1%st", sep, i, sep)
		tests = append(tests, playwright.Test{ID: id, Project: "p", File: file, Line: 1, Title: "t"})
		times[id] = time.Second
	}
	in := buildInput(playwright.Listing{Tests: tests}, times, 4)
	in.Overhead = playwright.Overhead{Worker: 4 * time.Second}
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	busy := 0
	var slowest time.Duration
	for _, s := range p.Shards {
		if len(s.IDs) > 0 {
			busy++
		}
		slowest = max(slowest, s.Cost)
	}
	if len(p.Shards) != 4 || busy != 4 || slowest != 9*time.Second {
		t.Fatalf("%d shards, %d busy, slowest %s: dropping one shard would raise the slowest from 9s to 11s, and wall time comes first", len(p.Shards), busy, slowest)
	}
}

func TestBuildChargesOverheadPerFileAndPerShard(t *testing.T) {
	l := serialListing(t)
	times := timesAll(l, time.Second)
	in := buildInput(l, times, 2)
	in.Overhead = playwright.Overhead{File: 200 * time.Millisecond, Worker: 3 * time.Second}
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range p.Shards {
		want := time.Duration(len(s.IDs))*time.Second + time.Duration(s.Files)*200*time.Millisecond + 3*time.Second
		if s.Cost != want {
			t.Fatalf("shard %d cost %s want %s", s.Index, s.Cost, want)
		}
	}
}

func TestBuildEstimatesAnUnknownTestFromItsSiblingsThenTheDefault(t *testing.T) {
	l := serialListing(t)
	alphaA := []string{
		find(t, l, "alpha", "a.spec.ts", "adds").ID,
		find(t, l, "alpha", "a.spec.ts", "math"+sep+"multiplies").ID,
		find(t, l, "alpha", "a.spec.ts", "math"+sep+"retries once").ID,
	}
	times := playwright.Times{alphaA[0]: 2 * time.Second, alphaA[1]: 4 * time.Second}
	in := buildInput(l, times, 1)
	in.Default = 7 * time.Second
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	known := 2*time.Second + 4*time.Second + 3*time.Second
	unknown := 17 * 7 * time.Second
	if got := p.Shards[0].Cost; got != known+unknown {
		t.Fatalf("cost %s want %s: the unknown sibling takes the median of 2s and 4s, every other test the default", got, known+unknown)
	}
}

func TestBuildFallsBackToPlaywrightsShardWhenNothingIsRecorded(t *testing.T) {
	l := serialListing(t)
	p, err := playwright.Build(buildInput(l, nil, 3))
	if err != nil {
		t.Fatal(err)
	}
	if p.Mode != playwright.ModeShard || !strings.Contains(p.Reason, "no timings recorded") || len(p.Shards) != 3 {
		t.Fatalf("mode %s reason %q shards %d", p.Mode, p.Reason, len(p.Shards))
	}
	argv, err := p.Select(2, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"npx", "playwright", "test", "--shard", "2/3", "--reporter=json"}
	if !slices.Equal(argv, want) {
		t.Fatalf("argv %q", argv)
	}
	if err := p.Check([][]byte{reportJSON(t, passed(l.Tests[0], 5))}); !errors.Is(err, balance.ErrIncomplete) {
		t.Fatalf("a shard-mode plan must still check completeness: %v", err)
	}
}

func TestBuildMakesExactlyKShardsAndAnEmptyOneRunsNothing(t *testing.T) {
	l := serialListing(t)
	l.Tests = l.Tests[:2]
	p, err := playwright.Build(buildInput(l, timesAll(l, time.Second), 5))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 5 {
		t.Fatalf("shards %d", len(p.Shards))
	}
	empty := 0
	for _, s := range p.Shards {
		if len(s.IDs) > 0 {
			continue
		}
		empty++
		argv, err := p.Select(s.Index, filepath.Join(t.TempDir(), "list.txt"))
		if err != nil || argv != nil {
			t.Fatalf("empty shard %d runs %q: %v", s.Index, argv, err)
		}
		if s.Cost != 0 {
			t.Fatalf("empty shard costs %s", s.Cost)
		}
	}
	if empty == 0 {
		t.Fatal("no empty shard")
	}
}

func TestSelectWritesTheTestListWithTheUsersArguments(t *testing.T) {
	l := serialListing(t)
	in := buildInput(l, timesAll(l, time.Second), 2)
	in.Reporters = []string{"line"}
	in.Args = []string{"--project", "alpha", "--workers=2"}
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "shard.txt")
	argv, err := p.Select(1, path)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != strings.Join(p.Shards[0].Lines, "\n")+"\n" {
		t.Fatalf("list %q", body)
	}
	want := []string{"npx", "playwright", "test", "--test-list", path, "--reporter=json,line", "--project", "alpha", "--workers=2"}
	if !slices.Equal(argv, want) {
		t.Fatalf("argv %q", argv)
	}
	if !strings.Contains(string(body), `[alpha] › serial.spec.ts:5 › checkout flow › pays [card] "now"`) && !strings.Contains(string(body), `[beta] › serial.spec.ts:5 › checkout flow › pays [card] "now"`) {
		t.Fatalf("the title with brackets and quotes is not in the list verbatim: %q", body)
	}
	if _, err := p.Select(9, path); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("missing shard: %v", err)
	}
}

func TestSelectGrepAnchorsAndEscapesTitlesOnAnOlderPlaywright(t *testing.T) {
	l := serialListing(t)
	in := buildInput(l, timesAll(l, time.Second), 1)
	in.Mode = playwright.ModeGrep
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	argv, err := p.Select(1, "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(argv, "--grep")
	if i < 0 {
		t.Fatalf("argv %q", argv)
	}
	pattern := argv[i+1]
	if !strings.HasPrefix(pattern, "/^(?:") || !strings.HasSuffix(pattern, `)(?: @\S+)*$/`) {
		t.Fatalf("pattern not anchored: %q", pattern)
	}
	if !strings.Contains(pattern, `alpha serial\.spec\.ts checkout flow pays \[card\] "now"`) {
		t.Fatalf("title not escaped: %q", pattern)
	}
	args := buildInput(l, timesAll(l, time.Second), 1)
	args.Mode, args.Args = playwright.ModeGrep, []string{"--grep", "@smoke"}
	if _, err := playwright.Build(args); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("user --grep with a grep plan: %v", err)
	}
}

func TestBuildRefusesATitleATestListCannotName(t *testing.T) {
	raw := `{"suites":[{"title":"a.spec.ts","file":"a.spec.ts","specs":[
	  {"title":"left › right","file":"a.spec.ts","line":2,"tests":[{"projectName":"p"}]}]}]}`
	l, err := newTests(t, raw, "Version 1.56.1").List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	narrowed := buildInput(l, timesAll(l, time.Second), 1)
	narrowed.Narrowed = true
	if _, err := playwright.Build(narrowed); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("title with the separator in a narrowed plan: %v", err)
	}
}

func TestBuildNamesATestInsideAnAnonymousDescribeTheWayPlaywrightDoes(t *testing.T) {
	raw := `{"suites":[{"title":"a.spec.ts","file":"a.spec.ts","suites":[
	  {"title":"outer","file":"a.spec.ts","suites":[{"title":"","file":"a.spec.ts","specs":[
	    {"title":"inside","file":"a.spec.ts","line":4,"tests":[{"projectName":"p"}]}]}]}]}]}`
	l, err := newTests(t, raw, "Version 1.56.1").List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	in := buildInput(l, timesAll(l, time.Second), 1)
	in.Narrowed = true
	p, err := playwright.Build(in)
	if err != nil || p.Mode != playwright.ModeList {
		t.Fatalf("mode %s err %v", p.Mode, err)
	}
	if want := "[p] › a.spec.ts:4 › outer › inside"; len(p.Shards) != 1 || !slices.Equal(p.Shards[0].Lines, []string{want}) {
		t.Fatalf("lines %v, want %q", p.Shards, want)
	}
}

func TestBuildNamesATestWithABlankEndByGrepWhenThePlanIsNarrowed(t *testing.T) {
	raw := `{"suites":[{"title":"a.spec.ts","file":"a.spec.ts","specs":[
	  {"title":"pads ","file":"a.spec.ts","line":2,"tests":[{"projectName":"p"}]},
	  {"title":"fine","file":"a.spec.ts","line":3,"tests":[{"projectName":"p"}]}]}]}`
	l, err := newTests(t, raw, "Version 1.56.1").List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	in := buildInput(l, timesAll(l, time.Second), 1)
	in.Narrowed = true
	p, err := playwright.Build(in)
	if err != nil || p.Mode != playwright.ModeGrep {
		t.Fatalf("mode %s err %v", p.Mode, err)
	}
	argv, err := p.Command(1, "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(argv, "--grep")
	if i < 0 || !strings.Contains(argv[i+1], `a\.spec\.ts pads |`) {
		t.Fatalf("argv %q", argv)
	}
}

func TestBuildLeavesTheSplitToPlaywrightForATitleATestListCannotNameWhenNothingIsNarrowed(t *testing.T) {
	for title, named := range map[string]string{"left › right": "left › right", `two\nlines`: `two\nlines`, `group\r\nof`: `group\r\nof`} {
		raw := `{"suites":[{"title":"a.spec.ts","file":"a.spec.ts","specs":[
	  {"title":"fine","file":"a.spec.ts","line":3,"tests":[{"projectName":"p","results":[{"status":"passed"}]}]}],"suites":[{"title":"outer ` + title + `","line":1,"specs":[
	  {"title":"` + title + `","file":"a.spec.ts","line":2,"tests":[{"projectName":"p","results":[{"status":"passed"}]}]}]}]}]}`
		l, err := newTests(t, raw, "Version 1.56.1").List(context.Background(), "/repo", nil)
		if err != nil {
			t.Fatal(err)
		}
		p, err := playwright.Build(buildInput(l, timesAll(l, time.Second), 2))
		if err != nil || p.Mode != playwright.ModeShard || !strings.Contains(p.Reason, "p › a.spec.ts:2 › outer "+named+" › "+named+")") {
			t.Fatalf("mode %s reason %q err %v", p.Mode, p.Reason, err)
		}
		if err := p.Check([][]byte{[]byte(raw)}); err != nil {
			t.Fatalf("the same names in the report: %v", err)
		}
	}
}

func TestSharedProjectTestsJoinEveryBusyShardAndAreCheckedOncePerShard(t *testing.T) {
	l := parallelListing(t)
	in := buildInput(l, timesAll(l, time.Second), 3)
	in.Shared = []string{"beta"}
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range p.Shards {
		count := 0
		for _, id := range s.IDs {
			if strings.HasPrefix(id, "beta"+sep) {
				count++
			}
		}
		if len(s.IDs) > 0 && count != 10 {
			t.Fatalf("shard %d holds %d of the 10 shared tests", s.Index, count)
		}
	}
	if err := p.Check(reportsOf(t, p, nil)); err != nil {
		t.Fatal(err)
	}
	reports := reportsOf(t, p, nil)
	if err := p.Check(reports[:2]); err == nil {
		t.Fatal("a missing shard passed")
	}
}

func TestPlanReadsTheVersionToChooseTheSelection(t *testing.T) {
	cases := []struct {
		version string
		mode    playwright.Mode
	}{{"Version 1.56.1\n", playwright.ModeList}, {"Version 1.49.1\n", playwright.ModeGrep}, {"Version 2.0.0\n", playwright.ModeList}}
	l := serialListing(t)
	unversioned := strings.Replace(fixture(t, "list-serial.json"), `"version": "1.56.1",`, "", 1)
	for _, c := range cases {
		p, err := newTests(t, unversioned, c.version).Plan(context.Background(), playwright.Options{Dir: "/repo", Count: 2, Times: timesAll(l, time.Second)})
		if err != nil {
			t.Fatal(err)
		}
		if p.Mode != c.mode {
			t.Fatalf("%q planned %s want %s", c.version, p.Mode, c.mode)
		}
	}
	withoutFlag, err := playwright.New(fakeRunner{list: unversioned, version: "garbled", help: fixture(t, "help-without.txt")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := withoutFlag.Plan(context.Background(), playwright.Options{Dir: "/repo", Count: 2, Times: timesAll(l, time.Second)})
	if err != nil || p.Mode != playwright.ModeGrep {
		t.Fatalf("unreadable version, help without the flag: %v %v", p.Mode, err)
	}
	if _, err := newTests(t, "{}", "Version 1.56.1").Plan(context.Background(), playwright.Options{Dir: "/repo", Count: 0}); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("count: %v", err)
	}
	if !playwright.AtLeast("1.56.1", 1, 56) || playwright.AtLeast("1.55.9", 1, 56) || playwright.AtLeast("", 1, 56) {
		t.Fatal("AtLeast")
	}
}

func TestPlanStartsNpxOnceWhenTheListingCarriesTheVersion(t *testing.T) {
	var calls [][]string
	pw, err := playwright.New(fakeRunner{list: strings.Replace(fixture(t, "list-serial.json"), `"version": "1.56.1"`, `"version": "1.49.1"`, 1), version: "Version 1.56.1", calls: &calls})
	if err != nil {
		t.Fatal(err)
	}
	l := serialListing(t)
	p, err := pw.Plan(context.Background(), playwright.Options{Dir: "/repo", Count: 2, Times: timesAll(l, time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || !slices.Contains(calls[0], "--list") || p.Mode != playwright.ModeGrep {
		t.Fatalf("npx calls %q, mode %s: want one listing whose version 1.49.1 picks grep", calls, p.Mode)
	}
	listing, err := pw.List(context.Background(), "/repo", nil)
	if err != nil || listing.Version != "1.49.1" {
		t.Fatalf("listing version %q %v", listing.Version, err)
	}
}

func TestBuildRejectsBadOptions(t *testing.T) {
	l := serialListing(t)
	in := buildInput(l, nil, 0)
	if _, err := playwright.Build(in); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("count: %v", err)
	}
	in = buildInput(l, nil, 1)
	in.Level = "suite"
	if _, err := playwright.Build(in); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("level: %v", err)
	}
	in = buildInput(l, playwright.Times{l.Tests[0].ID: -time.Second}, 1)
	if _, err := playwright.Build(in); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("negative: %v", err)
	}
	in = buildInput(l, nil, 1)
	in.Reporters = []string{"a,b"}
	if _, err := playwright.Build(in); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("reporter: %v", err)
	}
	if _, err := playwright.New(nil); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("nil runner: %v", err)
	}
}

func TestTimingsRoundTripIntoTheNextPlan(t *testing.T) {
	l := serialListing(t)
	first, err := playwright.Build(buildInput(l, nil, 2))
	if err != nil {
		t.Fatal(err)
	}
	if first.Mode != playwright.ModeShard {
		t.Fatal("the first run has no timings")
	}
	var results []playwright.Result
	for i, test := range l.Tests {
		results = append(results, playwright.Result{ID: test.ID, Outcome: playwright.OutcomePassed, Duration: time.Duration(i+1) * 100 * time.Millisecond})
	}
	results[0].Outcome = playwright.OutcomeSkipped
	results[1].Outcome = playwright.OutcomeDidNotRun
	file := timing.File{Schema: timing.Schema, Splitter: playwright.Splitter}
	if err := file.Record(playwright.TimingRun(results, time.Unix(1, 0).UTC())); err != nil {
		t.Fatal(err)
	}
	times := playwright.TimesOf(file)
	if len(times) != 18 || times[l.Tests[2].ID] != 300*time.Millisecond {
		t.Fatalf("times %d %v", len(times), times[l.Tests[2].ID])
	}
	next, err := playwright.Build(buildInput(l, times, 2))
	if err != nil {
		t.Fatal(err)
	}
	if next.Mode != playwright.ModeList || next.Known != 18 {
		t.Fatalf("mode %s known %d", next.Mode, next.Known)
	}
}

func TestPlanFileRoundTripsAndRefusesAMangledPlan(t *testing.T) {
	l := serialListing(t)
	p, err := playwright.Build(buildInput(l, timesAll(l, time.Second), 3))
	if err != nil {
		t.Fatal(err)
	}
	data, err := playwright.File{Task: "e2e", Version: "1.56.1", Plan: p}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	f, err := playwright.ParseFile(data)
	if err != nil {
		t.Fatal(err)
	}
	if f.Task != "e2e" || f.Plan.Digest != p.Digest || len(f.Plan.Shards) != 3 || f.Plan.Shards[2].IDs == nil && len(p.Shards[2].IDs) > 0 {
		t.Fatalf("round trip %+v", f)
	}
	if id := playwright.PlanID(data); len(id) != 16 || id == playwright.PlanID(append(data, ' ')) {
		t.Fatal("plan id")
	}
	bad := strings.Replace(string(data), `"index": 2`, `"index": 7`, 1)
	if _, err := playwright.ParseFile([]byte(bad)); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("mangled: %v", err)
	}
	if _, err := playwright.ParseFile([]byte(`{"schema":9}`)); !errors.Is(err, playwright.ErrInvalidInput) {
		t.Fatalf("schema: %v", err)
	}
}

func TestListingDigestChangesWhenATestIsAdded(t *testing.T) {
	l := serialListing(t)
	before := l.Digest()
	added := l
	added.Tests = append(slices.Clone(l.Tests), playwright.Test{ID: "alpha" + sep + "c.spec.ts:2" + sep + "new", Project: "alpha", File: "c.spec.ts", Line: 2, Title: "new"})
	if added.Digest() == before {
		t.Fatal("digest ignores an added test")
	}
	rev := l
	rev.Tests = slices.Clone(l.Tests)
	slices.Reverse(rev.Tests)
	if rev.Digest() != before {
		t.Fatal("digest depends on order")
	}
}

func TestBuildSplitsFilesWhenWholeFilesLeaveTheSlowestShardAboveTheEvenShare(t *testing.T) {
	files := map[string][]int{"extra.spec.ts": {120, 90, 90}, "long.spec.ts": {60, 50, 70}, "medium.spec.ts": {30, 45, 25, 20}, "short.spec.ts": {10, 15, 20, 15}}
	times := playwright.Times{}
	var suites []map[string]any
	for _, file := range slices.Sorted(maps.Keys(files)) {
		var specs []map[string]any
		for i, sec := range files[file] {
			title := "t" + strconv.Itoa(i)
			id, err := playwright.ID("chromium", file, i+1, title)
			if err != nil {
				t.Fatal(err)
			}
			specs = append(specs, map[string]any{"title": title, "file": file, "line": i + 1, "tests": []map[string]any{{"projectName": "chromium"}}})
			times[id] = time.Duration(sec) * time.Second
		}
		suites = append(suites, map[string]any{"title": file, "file": file, "specs": specs})
	}
	raw, err := json.Marshal(map[string]any{"config": map[string]any{"fullyParallel": true, "version": "1.56.1"}, "suites": suites})
	if err != nil {
		t.Fatal(err)
	}
	reading := newTests(t, string(raw), "Version 1.56.1").WithSources(func(string) ([]byte, error) { return []byte("test('t', () => {})\n"), nil })
	l, err := reading.List(t.Context(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	in := buildInput(l, times, 3)
	in.Overhead = playwright.DefaultOverhead
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	var slowest time.Duration
	for _, s := range p.Shards {
		slowest = max(slowest, s.Cost)
	}
	if limit := 230 * time.Second; slowest > limit {
		t.Fatalf("slowest shard %s above %s", slowest, limit)
	}
}

func TestAFileWhosePlaywrightRunsInOrderStaysWholeUnlessTheLevelIsTest(t *testing.T) {
	apart := map[string]string{}
	l := serialListing(t)
	for _, test := range l.Tests {
		if test.Project == "alpha" && test.File == "serial.spec.ts" {
			apart[test.ID] = ""
			if strings.HasPrefix(test.Title, "checkout flow") {
				apart[test.ID] = "/0/2/0"
			}
		}
	}
	told, err := json.Marshal(map[string]any{"apart": apart})
	if err != nil {
		t.Fatal(err)
	}
	tests, err := playwright.New(toldRunner{list: fixture(t, "list-serial.json"), facts: string(told)})
	if err != nil {
		t.Fatal(err)
	}
	tests = tests.WithSources(func(file string) ([]byte, error) {
		return os.ReadFile(filepath.Join("testdata", "serial", "tests", file))
	})
	if l, err = tests.List(t.Context(), "/repo", nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		level   string
		workers int
		cut     map[string]bool
	}{
		{playwright.LevelAuto, 1, map[string]bool{"alpha serial.spec.ts": true}},
		{playwright.LevelAuto, 3, map[string]bool{"alpha serial.spec.ts": true}},
		{playwright.LevelTest, 1, map[string]bool{"alpha serial.spec.ts": true, "beta serial.spec.ts": true, "alpha a.spec.ts": true, "beta a.spec.ts": true}},
	} {
		heavy := map[string]string{playwright.LevelAuto: "alpha serial.spec.ts", playwright.LevelTest: "beta a.spec.ts"}[c.level]
		times := timesAll(l, time.Second)
		for _, test := range l.Tests {
			if name := test.Project + " " + test.File; name == heavy || name == "beta a.spec.ts" {
				times[test.ID] = 20 * time.Second
			}
		}
		in := buildInput(l, times, 6)
		in.Level, in.Workers = c.level, c.workers
		p, err := playwright.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		at, groups := map[string]map[int]bool{}, map[string]map[int]bool{}
		add := func(m map[string]map[int]bool, key string, shard int) {
			if m[key] == nil {
				m[key] = map[int]bool{}
			}
			m[key][shard] = true
		}
		for _, test := range p.Tests {
			add(at, test.Project+" "+test.File, shardOf(p, test.ID))
			if strings.HasPrefix(test.Title, "checkout flow") {
				add(groups, test.Project, shardOf(p, test.ID))
			}
		}
		for file, shards := range at {
			if (len(shards) > 1) && !c.cut[file] {
				t.Errorf("level %s, %d workers: %s is cut over shards %v", c.level, c.workers, file, shards)
			}
		}
		if c.workers == 1 && len(at[heavy]) < 2 {
			t.Errorf("level %s, %d workers: %s is not cut: %v", c.level, c.workers, heavy, at)
		}
		for project, shards := range groups {
			if len(shards) != 1 {
				t.Errorf("level %s: the serial group of %s is cut", c.level, project)
			}
		}
	}
}

func TestAPlanWhoseSlowestShardIsOneWholeFileSaysHowToCutIt(t *testing.T) {
	for name, l := range map[string]playwright.Listing{"in order": serialListing(t), "fully parallel": parallelListing(t)} {
		times := timesAll(l, 10*time.Millisecond)
		for _, test := range l.Tests {
			if test.Project == "alpha" && test.File == "a.spec.ts" {
				times[test.ID] = 5 * time.Second
			}
		}
		p, err := playwright.Build(buildInput(l, times, 2))
		if err != nil {
			t.Fatal(err)
		}
		said := strings.Contains(strings.Join(p.Notes, "\n"), "the slowest shard is one file, a.spec.ts")
		if said != (name == "in order") {
			t.Errorf("%s: notes %q", name, p.Notes)
		}
	}
}
