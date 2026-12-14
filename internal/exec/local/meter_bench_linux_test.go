package local

import (
	"os"
	"testing"
)

func BenchmarkStatOf(b *testing.B) {
	pid := os.Getpid()
	b.ReportAllocs()
	for b.Loop() {
		statOf(pid)
	}
}

func BenchmarkMembersOf(b *testing.B) {
	groups := map[int]bool{-1: true}
	b.ReportAllocs()
	for b.Loop() {
		membersOf(groups)
	}
}

func BenchmarkLargestRSSKiB(b *testing.B) {
	pid := os.Getpid()
	b.ReportAllocs()
	for b.Loop() {
		largestRSSKiB(pid)
	}
}
