package catalog

import (
	"bytes"
	"encoding/binary"
	"hash/fnv"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func fault(t *testing.T) {
	t.Helper()
	for _, spec := range strings.Split(os.Getenv("VTC_EXAMPLE_FAULT"), ",") {
		kind, name, _ := strings.Cut(spec, ":")
		if name == "" {
			name = "TestTea"
		}
		if kind == "" || name != t.Name() {
			continue
		}
		switch kind {
		case "fail":
			t.Fatalf("Price(%q) returned a stale price", name)
		case "flaky":
			if flake(t) {
				t.Fatalf("price cache returned a stale entry for %s", name)
			}
		case "timeout":
			time.Sleep(time.Hour)
		case "panic":
			panic("catalog: nil price table in " + name)
		case "huge":
			line := strings.Repeat("x", 1023)
			for i := range 300 {
				t.Logf("%04d %s", i, line)
			}
			t.Fatal("price dump exceeded 256 KB")
		case "nonutf8":
			t.Logf("price label %s", []byte{0xff, 0xfe, 'p', 0xc3, 0x28, 0x80})
			t.Fatal("price label is not valid UTF-8")
		default:
			t.Fatalf("VTC_EXAMPLE_FAULT: unknown kind %q", kind)
		}
	}
}

func flake(t *testing.T) bool {
	seed, _ := strconv.ParseUint(os.Getenv("VTC_EXAMPLE_SEED"), 10, 64)
	rate, err := strconv.ParseUint(os.Getenv("VTC_EXAMPLE_FLAKE_RATE"), 10, 64)
	if err != nil || rate == 0 {
		rate = 3
	}
	attempt := uint64(time.Now().UnixNano())
	if dir := os.Getenv("VTC_EXAMPLE_STATE"); dir != "" {
		path := filepath.Join(dir, t.Name())
		b, _ := os.ReadFile(path)
		n, _ := strconv.ParseUint(string(bytes.TrimSpace(b)), 10, 64)
		if err := os.WriteFile(path, []byte(strconv.FormatUint(n+1, 10)), 0o600); err != nil {
			t.Fatal(err)
		}
		attempt = n
	}
	h := fnv.New64a()
	_ = binary.Write(h, binary.LittleEndian, [2]uint64{seed, attempt})
	_, _ = h.Write([]byte(t.Name()))
	return h.Sum64()%rate == 0
}
