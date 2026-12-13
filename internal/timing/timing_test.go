package timing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 2 && os.Args[1] == "timing-child" {
		if err := childRecord(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestEstimateNearestRankP75(t *testing.T) {
	cases := []struct {
		ms   []int64
		want int64
	}{
		{[]int64{10}, 10},
		{[]int64{10, 20}, 20},
		{[]int64{10, 20, 30}, 30},
		{[]int64{10, 20, 30, 40}, 30},
		{[]int64{10, 20, 30, 40, 50}, 40},
		{[]int64{50, 10, 40, 20, 30}, 40},
	}
	for _, tc := range cases {
		got, ok := fileWith(tc.ms, true).Estimate("u")
		if !ok || got != time.Duration(tc.want)*time.Millisecond {
			t.Fatalf("samples %v: got %s ok=%v want %dms", tc.ms, got, ok, tc.want)
		}
	}
}

func TestEstimateUsesPassingSamplesThenAllThenUnknown(t *testing.T) {
	mixed := File{Units: map[string]Unit{"u": {Samples: []Sample{
		{Milliseconds: 10, Pass: true, At: time.Unix(1, 0).UTC()},
		{Milliseconds: 20, Pass: true, At: time.Unix(2, 0).UTC()},
		{Milliseconds: 30, Pass: true, At: time.Unix(3, 0).UTC()},
		{Milliseconds: 1, Pass: false, At: time.Unix(4, 0).UTC()},
		{Milliseconds: 1, Pass: false, At: time.Unix(5, 0).UTC()},
	}}}}
	got, ok := mixed.Estimate("u")
	if !ok || got != 30*time.Millisecond {
		t.Fatalf("passing p75 = %s ok=%v", got, ok)
	}
	failed := fileWith([]int64{10, 20, 30, 40}, false)
	got, ok = failed.Estimate("u")
	if !ok || got != 30*time.Millisecond {
		t.Fatalf("fallback p75 = %s ok=%v", got, ok)
	}
	if _, ok := mixed.Estimate("missing"); ok {
		t.Fatal("missing unit was known")
	}
	empty := File{Units: map[string]Unit{"u": {}}}
	if _, ok := empty.Estimate("u"); ok {
		t.Fatal("empty unit was known")
	}
}

func TestOneOutlierMovesEstimateByAtMostAQuarter(t *testing.T) {
	base, ok := fileWith([]int64{80, 100, 100, 120}, true).Estimate("u")
	if !ok || base != 100*time.Millisecond {
		t.Fatalf("base %s ok=%v", base, ok)
	}
	with := fileWith([]int64{80, 100, 100, 120, 10000}, true)
	got, ok := with.Estimate("u")
	if !ok {
		t.Fatal("outlier set unknown")
	}
	if got == 10000*time.Millisecond {
		t.Fatal("estimate followed the outlier")
	}
	moved := math.Abs(float64(got-base)) / float64(base)
	if moved > 0.25 {
		t.Fatalf("estimate moved from %s to %s (%.3f)", base, got, moved)
	}
}

func TestSpreadAndNoisy(t *testing.T) {
	third := fileWith([]int64{100, 150, 200}, true)
	ratio, ok := third.Spread("u")
	if !ok {
		t.Fatal("spread unknown")
	}
	if math.Abs(ratio-(100.0/150.0)) > 1e-12 {
		t.Fatalf("spread %v", ratio)
	}
	if !third.Noisy("u") {
		t.Fatal("spread above 0.5 was quiet")
	}
	exact := fileWith([]int64{100, 100, 150}, true)
	ratio, ok = exact.Spread("u")
	if !ok || ratio != 0.5 {
		t.Fatalf("boundary spread %v ok=%v", ratio, ok)
	}
	if exact.Noisy("u") {
		t.Fatal("spread of 0.5 is above the threshold")
	}
	if !fileWith([]int64{100, 100, 151}, true).Noisy("u") {
		t.Fatal("spread above 0.5 was quiet")
	}
	flat := fileWith([]int64{100, 105, 110}, true)
	if flat.Noisy("u") {
		t.Fatal("tight samples were noisy")
	}
	zeros := fileWith([]int64{0, 0, 5}, true)
	ratio, ok = zeros.Spread("u")
	if !ok || !math.IsInf(ratio, 1) || !zeros.Noisy("u") {
		t.Fatalf("zero p50 spread %v ok=%v", ratio, ok)
	}
	if ratio, ok = fileWith([]int64{0, 0, 0}, true).Spread("u"); !ok || ratio != 0 {
		t.Fatalf("flat zero spread %v ok=%v", ratio, ok)
	}
	if fileWith(nil, true).Noisy("missing") {
		t.Fatal("unknown unit was noisy")
	}
	path := filepath.Join(t.TempDir(), "t.json")
	if err := Write(path, flat); err != nil {
		t.Fatal(err)
	}
	noisy, err := (Store{Path: path, Noise: 0.01}).Noisy("u")
	if err != nil || !noisy {
		t.Fatalf("custom threshold noisy=%v err=%v", noisy, err)
	}
}

func TestRecordKeepsLastNByRunTime(t *testing.T) {
	var f File
	f.Keep = 2
	for _, sec := range []int64{10, 30, 20} {
		err := f.Record(Run{
			At:    time.Unix(sec, 0).UTC(),
			Units: []Result{{Unit: "u", Milliseconds: sec, Pass: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	got := f.Units["u"].Samples
	if len(got) != 2 || got[0].Milliseconds != 20 || got[1].Milliseconds != 30 {
		t.Fatalf("%+v", got)
	}
	err := f.Record(Run{
		At: time.Unix(40, 0).UTC(),
		Build: map[string]Cost{
			"example.com/pkg": {Compile: 1.5, Link: 0.25},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = f.Record(Run{
		At: time.Unix(40, 0).UTC(),
		Build: map[string]Cost{
			"example.com/pkg": {Compile: 1.5, Link: 0.5},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.Build["example.com/pkg"].Link != 0.5 {
		t.Fatalf("build %+v", f.Build["example.com/pkg"])
	}
	d, ok := f.Estimate("u")
	if !ok || d != 30*time.Millisecond {
		t.Fatalf("build cost leaked into estimate %s ok=%v", d, ok)
	}
}

func TestSchema1ConvertsAndSurvivesRecord(t *testing.T) {
	raw := []byte(`{"schema":1,"step":"test","splitter":"gotest","units_ms":{"example.com/m/p":20000,"example.com/m/p TestA":10000,"example.com/m/p TestB":10000,"example.com/m/q":100}}`)
	parsed, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Schema != Schema || parsed.Step != "test" || parsed.Splitter != "gotest" {
		t.Fatalf("%+v", parsed)
	}
	want := map[string]int64{
		"example.com/m/p":       20000,
		"example.com/m/p TestA": 10000,
		"example.com/m/p TestB": 10000,
		"example.com/m/q":       100,
	}
	if len(parsed.Units) != len(want) {
		t.Fatalf("units %d", len(parsed.Units))
	}
	for name, ms := range want {
		samples := parsed.Units[name].Samples
		if len(samples) != 1 || samples[0].Milliseconds != ms || !samples[0].Pass || !samples[0].At.Equal(time.Unix(0, 0)) {
			t.Fatalf("%s %+v", name, samples)
		}
		d, ok := parsed.Estimate(name)
		if !ok || d != time.Duration(ms)*time.Millisecond {
			t.Fatalf("%s estimate %s", name, d)
		}
	}
	body, err := parsed.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(body, []byte("units_ms")) {
		t.Fatalf("legacy key kept: %s", body)
	}
	path := filepath.Join(t.TempDir(), "test.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	err = (Store{Path: path}).Record(Run{
		At:    time.Unix(50, 0).UTC(),
		Units: []Result{{Unit: "example.com/m/p", Milliseconds: 21000, Pass: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Step != "test" || got.Splitter != "gotest" {
		t.Fatalf("identity %+v %+v", got.Step, got.Splitter)
	}
	pkg := got.Units["example.com/m/p"].Samples
	if len(pkg) != 2 || pkg[0].Milliseconds != 20000 || pkg[1].Milliseconds != 21000 {
		t.Fatalf("package samples %+v", pkg)
	}
	if len(got.Units["example.com/m/q"].Samples) != 1 || got.Units["example.com/m/q"].Samples[0].Milliseconds != 100 {
		t.Fatalf("q %+v", got.Units["example.com/m/q"])
	}
}

func TestMergeOrderIndependent(t *testing.T) {
	dir := t.TempDir()
	bodies := []string{
		`{
  "schema": 2,
  "keep": 4,
  "step": "test",
  "splitter": "gotest",
  "units": {
    "a": {"samples": [
      {"ms": 10, "at": "2026-01-01T00:00:01Z", "pass": true},
      {"ms": 50, "at": "2026-01-01T00:00:05Z", "pass": true}
    ]},
    "b": {"samples": [{"ms": 5, "at": "2026-01-01T00:00:02Z", "pass": true}]}
  },
  "build": {
    "example.com/pkg": {"compile_s": 1.5, "link_s": 0.25, "at": "2026-01-01T00:00:05Z"}
  }
}`,
		`{"build":{"example.com/pkg":{"link_s":0.5,"compile_s":1.5,"at":"2026-01-01T00:00:05Z"},"example.com/old":{"compile_s":9,"link_s":9,"at":"2026-01-01T00:00:04Z"}},"keep":5,"schema":2,"splitter":"gotest","step":"test","units":{"a":{"samples":[{"pass":false,"at":"2026-01-01T00:00:03Z","ms":30},{"pass":true,"ms":40,"at":"2026-01-01T00:00:04Z"}]},"c":{"samples":[{"ms":8,"at":"2026-01-01T00:00:04Z","pass":true}]}}}`,
		`{"schema":1,"step":"test","splitter":"gotest","units_ms":{"a":100,"d":7}}`,
	}
	paths := make([]string, len(bodies))
	for i, body := range bodies {
		paths[i] = filepath.Join(dir, fmt.Sprintf("%d.json", i))
		if err := os.WriteFile(paths[i], []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	merged, err := Merge(paths...)
	if err != nil {
		t.Fatal(err)
	}
	want, err := merged.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	samples := merged.Units["a"].Samples
	gotMS := make([]int64, len(samples))
	for i, sample := range samples {
		gotMS[i] = sample.Milliseconds
	}
	if !slices.Equal(gotMS, []int64{100, 10, 30, 40, 50}) {
		t.Fatalf("interleave %v", gotMS)
	}
	if samples[2].Pass {
		t.Fatal("failed sample was marked passing")
	}
	if merged.Build["example.com/pkg"].Link != 0.5 || merged.Build["example.com/old"].Compile != 9 {
		t.Fatalf("build %+v", merged.Build)
	}
	if _, ok := merged.Units["d"]; !ok {
		t.Fatal("legacy unit d was dropped")
	}
	if bytes.Contains(want, []byte("units_ms")) || !bytes.Contains(want, []byte(`"pass":false`)) {
		t.Fatalf("%s", want)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 30 {
		rng.Shuffle(len(paths), func(i, j int) {
			paths[i], paths[j] = paths[j], paths[i]
		})
		again, err := Merge(paths...)
		if err != nil {
			t.Fatal(err)
		}
		body, err := again.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(body, want) {
			t.Fatalf("order changed bytes\n%s", body)
		}
	}
	dst := filepath.Join(dir, "merged.json")
	if err := Write(dst, merged); err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(onDisk, want) {
		t.Fatalf("disk %s", onDisk)
	}
}

func TestMergeKeepsTheLargestWindow(t *testing.T) {
	dir := t.TempDir()
	older := filepath.Join(dir, "older.json")
	newer := filepath.Join(dir, "newer.json")
	if err := os.WriteFile(older, []byte(`{"schema":2,"keep":2,"units":{"a":{"samples":[{"ms":1,"at":"2026-01-01T00:00:01Z","pass":true},{"ms":2,"at":"2026-01-01T00:00:02Z","pass":true}]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte(`{"schema":2,"keep":2,"units":{"a":{"samples":[{"ms":3,"at":"2026-01-01T00:00:03Z","pass":true}]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Merge(newer, older)
	if err != nil {
		t.Fatal(err)
	}
	if got.Keep != 2 || len(got.Units["a"].Samples) != 2 {
		t.Fatalf("keep %d samples %+v", got.Keep, got.Units["a"].Samples)
	}
	if got.Units["a"].Samples[0].Milliseconds != 2 || got.Units["a"].Samples[1].Milliseconds != 3 {
		t.Fatalf("%+v", got.Units["a"].Samples)
	}
	wider := filepath.Join(dir, "wider.json")
	if err := os.WriteFile(wider, []byte(`{"schema":2,"keep":3,"units":{"a":{"samples":[{"ms":4,"at":"2026-01-01T00:00:04Z","pass":true}]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = Merge(older, newer, wider)
	if err != nil {
		t.Fatal(err)
	}
	if got.Keep != 3 || len(got.Units["a"].Samples) != 3 || got.Units["a"].Samples[0].Milliseconds != 2 {
		t.Fatalf("keep %d samples %+v", got.Keep, got.Units["a"].Samples)
	}
}

func TestMergeRejectsConflictingIdentity(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.json")
	b := filepath.Join(dir, "b.json")
	if err := os.WriteFile(a, []byte(`{"schema":2,"keep":5,"step":"test","units":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte(`{"schema":2,"keep":5,"step":"lint","units":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Merge(a, b)
	if !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	_, err = Merge(b, a)
	if !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestTwoProcessesKeepEverySample(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "times.json")
	legacy := `{"schema":1,"step":"test","splitter":"gotest","units_ms":{"legacy":1234}}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := func(tag string, base int64) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "timing-child")
		cmd.Env = append(os.Environ(),
			"TIMING_PATH="+path,
			"TIMING_TAG="+tag,
			"TIMING_BASE="+strconv.FormatInt(base, 10),
			"TIMING_COUNT=20",
			"TIMING_KEEP=100",
		)
		cmd.Stdout = &bytes.Buffer{}
		cmd.Stderr = cmd.Stdout
		return cmd
	}
	a := start("a", 1_700_000_000)
	b := start("b", 1_800_000_000)
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	errA := a.Wait()
	errB := b.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("a=%v %s b=%v %s", errA, a.Stdout, errB, b.Stdout)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Step != "test" || got.Splitter != "gotest" {
		t.Fatalf("identity %s %s", got.Step, got.Splitter)
	}
	legacySamples := got.Units["legacy"].Samples
	if len(legacySamples) != 1 || legacySamples[0].Milliseconds != 1234 || !legacySamples[0].Pass {
		t.Fatalf("legacy %+v", legacySamples)
	}
	for _, proc := range []struct {
		tag  string
		base int64
	}{{"a", 1_700_000_000}, {"b", 1_800_000_000}} {
		shared := indexSamples(got.Units["shared"].Samples)
		only := indexSamples(got.Units["only-"+proc.tag].Samples)
		for i := 0; i < 20; i++ {
			at := time.Unix(proc.base+int64(i), 0).UTC()
			sharedKey := sampleKey{proc.base + int64(i), at, i%2 == 0}
			if !shared[sharedKey] {
				t.Fatalf("missing shared %s %+v", proc.tag, sharedKey)
			}
			onlyKey := sampleKey{proc.base + 10_000 + int64(i), at, true}
			if !only[onlyKey] {
				t.Fatalf("missing only-%s %+v", proc.tag, onlyKey)
			}
		}
	}
	if len(got.Units["shared"].Samples) != 40 {
		t.Fatalf("shared %d", len(got.Units["shared"].Samples))
	}
	winner := got.Build["example.com/pkg"]
	if winner.Compile != float64(1_800_000_000+19) || winner.Link != 1.5 {
		t.Fatalf("build %+v", winner)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", entry.Name())
		}
	}
}

func TestBytesDoNotEscapeHTML(t *testing.T) {
	var f File
	err := f.Record(Run{
		At:    time.Unix(1, 0).UTC(),
		Units: []Result{{Unit: "a<b>&c", Milliseconds: 1, Pass: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := f.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`"a<b>&c"`)) {
		t.Fatalf("%s", body)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := Parse([]byte("{")); err == nil {
		t.Fatal("garbage parsed")
	}
	if _, err := Parse([]byte(`{"schema":3,"units":{}}`)); err == nil {
		t.Fatal("schema 3 parsed")
	}
	path := filepath.Join(t.TempDir(), "t.json")
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := (Store{Path: path}).Record(Run{
		At:    time.Unix(1, 0).UTC(),
		Units: []Result{{Unit: "u", Milliseconds: 1, Pass: true}},
	})
	if err == nil {
		t.Fatal("record rewrote a corrupt file")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "{" {
		t.Fatalf("corrupt file changed to %s", body)
	}
}

func BenchmarkEstimate10000(b *testing.B) {
	f, names := manyUnits(10000)
	for b.Loop() {
		var total time.Duration
		for _, name := range names {
			d, ok := f.Estimate(name)
			if !ok {
				b.Fatal("unknown")
			}
			total += d
		}
		estimateSink = total
	}
}

var estimateSink time.Duration

func manyUnits(n int) (File, []string) {
	f := File{Schema: Schema, Keep: DefaultKeep, Units: make(map[string]Unit, n)}
	names := make([]string, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("unit/%05d", i)
		names[i] = name
		samples := make([]Sample, DefaultKeep)
		for j := 0; j < DefaultKeep; j++ {
			samples[j] = Sample{
				Milliseconds: int64(100 + j*10 + i%7),
				At:           time.Unix(int64(j+1), 0).UTC(),
				Pass:         j != 1,
			}
		}
		f.Units[name] = Unit{Samples: samples}
	}
	return f, names
}

func fileWith(ms []int64, pass bool) File {
	samples := make([]Sample, len(ms))
	for i, v := range ms {
		samples[i] = Sample{Milliseconds: v, At: time.Unix(int64(i+1), 0).UTC(), Pass: pass}
	}
	return File{Schema: Schema, Keep: DefaultKeep, Units: map[string]Unit{"u": {Samples: samples}}}
}

type sampleKey struct {
	ms   int64
	at   time.Time
	pass bool
}

func indexSamples(samples []Sample) map[sampleKey]bool {
	out := make(map[sampleKey]bool, len(samples))
	for _, sample := range samples {
		out[sampleKey{sample.Milliseconds, sample.At, sample.Pass}] = true
	}
	return out
}

func childRecord() error {
	path := os.Getenv("TIMING_PATH")
	tag := os.Getenv("TIMING_TAG")
	base, err := strconv.ParseInt(os.Getenv("TIMING_BASE"), 10, 64)
	if err != nil {
		return err
	}
	count, err := strconv.Atoi(os.Getenv("TIMING_COUNT"))
	if err != nil {
		return err
	}
	keep, err := strconv.Atoi(os.Getenv("TIMING_KEEP"))
	if err != nil {
		return err
	}
	store := Store{Path: path, Keep: keep}
	for i := 0; i < count; i++ {
		err := store.Record(Run{
			At: time.Unix(base+int64(i), 0).UTC(),
			Units: []Result{
				{Unit: "shared", Milliseconds: base + int64(i), Pass: i%2 == 0},
				{Unit: "only-" + tag, Milliseconds: base + 10_000 + int64(i), Pass: true},
			},
			Build: map[string]Cost{
				"example.com/pkg": {Compile: float64(base + int64(i)), Link: 1.5},
			},
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func writeTimingFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mergedBytes(t *testing.T, paths ...string) []byte {
	t.Helper()
	merged, err := Merge(paths...)
	if err != nil {
		t.Fatal(err)
	}
	body, err := merged.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestMergeIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.json")
	b := filepath.Join(dir, "b.json")
	writeTimingFile(t, a, `{"schema":2,"keep":5,"units":{"u":{"samples":[{"ms":10,"at":"2026-01-01T00:00:01Z","pass":true},{"ms":20,"at":"2026-01-01T00:00:02Z","pass":true}]}}}`)
	writeTimingFile(t, b, `{"schema":2,"keep":5,"units":{"u":{"samples":[{"ms":20,"at":"2026-01-01T00:00:02Z","pass":true},{"ms":30,"at":"2026-01-01T00:00:03Z","pass":false}]}}}`)

	norm, err := Merge(a)
	if err != nil {
		t.Fatal(err)
	}
	normBody, err := norm.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if got := mergedBytes(t, a, a); !bytes.Equal(got, normBody) {
		t.Fatalf("Merge(a, a) != a\n%s\n%s", got, normBody)
	}

	ab, err := Merge(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(ab.Units["u"].Samples); n != 3 {
		t.Fatalf("shared sample kept twice: %d samples", n)
	}
	abPath := filepath.Join(dir, "ab.json")
	if err := Write(abPath, ab); err != nil {
		t.Fatal(err)
	}
	want := mergedBytes(t, a, b)
	if got := mergedBytes(t, a, abPath); !bytes.Equal(got, want) {
		t.Fatalf("Merge(a, Merge(a, b)) != Merge(a, b)\n%s\n%s", got, want)
	}
	if got := mergedBytes(t, b, a, abPath, a); !bytes.Equal(got, want) {
		t.Fatalf("re-merge changed bytes\n%s", got)
	}
}

func TestMergeKeepsSamplesWithSameRunTimeAndDifferentDuration(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.json")
	b := filepath.Join(dir, "b.json")
	writeTimingFile(t, a, `{"schema":2,"keep":5,"units":{"u":{"samples":[{"ms":10,"at":"2026-01-01T00:00:01Z","pass":true}]}}}`)
	writeTimingFile(t, b, `{"schema":2,"keep":5,"units":{"u":{"samples":[{"ms":11,"at":"2026-01-01T00:00:01Z","pass":true}]}}}`)
	merged, err := Merge(a, b)
	if err != nil {
		t.Fatal(err)
	}
	samples := merged.Units["u"].Samples
	if len(samples) != 2 || samples[0].Milliseconds != 10 || samples[1].Milliseconds != 11 {
		t.Fatalf("samples %+v", samples)
	}
	if got, want := mergedBytes(t, b, a), mergedBytes(t, a, b); !bytes.Equal(got, want) {
		t.Fatalf("order changed bytes\n%s", got)
	}
}
