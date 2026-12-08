package gotest

import (
	"strings"
	"testing"
)

func TestAShardTooLongForAWindowsProgramRunsThroughPlainGoTest(t *testing.T) {
	long := "'/x/self' go-test -json " + strings.Repeat("example.com/p ", 4000)
	if got := fitArgs(long, "'/x/self' go-test", "go test", osArgLimit("windows")); !strings.HasPrefix(got, "go test -json") {
		t.Fatalf("a long shard must run through go test, got %.40s", got)
	}
	if got := fitArgs("'/x/self' go-test -json a", "'/x/self' go-test", "go test", osArgLimit("windows")); !strings.HasPrefix(got, "'/x/self' go-test") {
		t.Fatalf("a short shard must keep go-test, got %s", got)
	}
	if got := fitArgs(long, "'/x/self' go-test", "go test", osArgLimit("linux")); got != long {
		t.Fatal("no limit applies off Windows")
	}
}
