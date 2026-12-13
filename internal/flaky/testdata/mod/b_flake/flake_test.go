package flake

import (
	"os"
	"strconv"
	"testing"
)

func TestHalf(t *testing.T) {
	path := os.Getenv("FLAKY_COUNT_FILE")
	if path == "" {
		t.Fatal("FLAKY_COUNT_FILE is unset")
	}
	n := 0
	if data, err := os.ReadFile(path); err == nil {
		n, _ = strconv.Atoi(string(data))
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	n++
	if err := os.WriteFile(path, []byte(strconv.Itoa(n)), 0o600); err != nil {
		t.Fatal(err)
	}
	if n%2 == 1 {
		t.Fatalf("odd count %d", n)
	}
}
