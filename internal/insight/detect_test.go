package insight_test

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"testing"

	"github.com/versatile-sh/vtc/internal/insight"
)

func uv(x uint64) []byte { return binary.AppendUvarint(nil, x) }

func num(n int, v uint64) []byte { return append(uv(uint64(n)<<3), uv(v)...) }

func msg(n int, parts ...[]byte) []byte {
	payload := bytes.Join(parts, nil)
	out := append(uv(uint64(n)<<3|2), uv(uint64(len(payload)))...)
	return append(out, payload...)
}

func packed(n int, vals ...uint64) []byte {
	var p []byte
	for _, v := range vals {
		p = append(p, uv(v)...)
	}
	return msg(n, p)
}

func cpuProfile(t *testing.T) []byte {
	t.Helper()
	strs := []string{"", "samples", "count", "cpu", "nanoseconds", "regexp.MustCompile", "/goroot/src/regexp/regexp.go",
		"example.com/m/a.parse", "/src/m/a/a.go", "regexp.compile", "example.com/m/a.work"}
	var parts [][]byte
	parts = append(parts, msg(1, num(1, 1), num(2, 2)), msg(1, num(1, 3), num(2, 4)))
	parts = append(parts,
		msg(2, packed(1, 1, 2, 3), packed(2, 3, 30_000_000)),
		msg(2, packed(1, 4), packed(2, 7, 70_000_000)),
	)
	for _, l := range [][3]uint64{{1, 4, 100}, {2, 1, 50}, {3, 2, 12}, {4, 3, 20}} {
		parts = append(parts, msg(4, num(1, l[0]), msg(4, num(1, l[1]), num(2, l[2]))))
	}
	for _, f := range [][3]uint64{{1, 5, 6}, {2, 7, 8}, {3, 10, 8}, {4, 9, 6}} {
		parts = append(parts, msg(5, num(1, f[0]), num(2, f[1]), num(4, f[2])))
	}
	for _, s := range strs {
		parts = append(parts, msg(6, []byte(s)))
	}
	parts = append(parts, num(10, 1_000_000_000))
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(bytes.Join(parts, nil)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return gz.Bytes()
}

func TestParseProfileReadsStacksAndValues(t *testing.T) {
	p, err := insight.ParseProfile(cpuProfile(t))
	if err != nil {
		t.Fatal(err)
	}
	total, at, ok := p.Total("cpu")
	if !ok || at != 1 || total != 100_000_000 || p.DurationNanos != 1_000_000_000 || len(p.Stacks) != 2 {
		t.Fatalf("profile %+v: total %d at %d", p, total, at)
	}
	leaf := p.Stacks[0].Frames
	if len(leaf) != 3 || leaf[0].Func != "regexp.compile" || leaf[2].File != "/src/m/a/a.go" || leaf[2].Line != 12 {
		t.Fatalf("stack frames %+v", leaf)
	}
	if _, err := insight.ParseProfile([]byte{0xff, 0xff}); err == nil {
		t.Fatal("garbage parsed as a profile")
	}
}

func TestDetectNamesTheSiteShareAndFix(t *testing.T) {
	p, err := insight.ParseProfile(cpuProfile(t))
	if err != nil {
		t.Fatal(err)
	}
	found := insight.Detect(insight.Collected{
		Package: "example.com/m/a", WallMS: 8_000, CPU: p, GOROOT: "/goroot",
		Source: insight.Source{
			Tests:  []insight.SourceTest{{Name: "TestSlow", Site: insight.Site{File: "a/a_test.go", Line: 9}}, {Name: "TestQuick", Site: insight.Site{File: "a/a_test.go", Line: 30}, Short: true}},
			Sleeps: []insight.Site{{File: "a/a_test.go", Line: 14}},
		},
		Tests: map[string]int64{"TestSlow": 6_000, "TestQuick": 7_000},
	})
	byKind := map[string]insight.Finding{}
	for _, f := range found {
		if f.Fix == "" {
			t.Errorf("finding without a fix class: %+v", f)
		}
		byKind[f.Kind] = f
	}
	if f := byKind[insight.KindRegexpCompile]; f.Subject != "/src/m/a/a.go:12" || f.Evidence["share_pct"] != 30 {
		t.Fatalf("regexp finding %+v, want the caller site at 30%%", f)
	}
	if f := byKind[insight.KindSleepBound]; f.Subject != "a/a_test.go:14" || f.Evidence["cpu_ms"] != 100 {
		t.Fatalf("sleep finding %+v, want the first time.Sleep site", f)
	}
	if f := byKind[insight.KindIgnoresShort]; f.Subject != "a/a_test.go:9" {
		t.Fatalf("ignores-short finding %+v, want TestSlow only", f)
	}
	if len(found) != 3 {
		t.Fatalf("findings %+v, want regexp, sleep and ignores-short only", found)
	}
}
