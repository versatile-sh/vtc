package local

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func referenceStatOf(pid int) (state byte, ppid, pgid int) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0, 0
	}
	s := string(raw)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+2:])
	if len(fields) < 3 {
		return 0, 0, 0
	}
	ppid, _ = strconv.Atoi(fields[1])
	pgid, _ = strconv.Atoi(fields[2])
	return fields[0][0], ppid, pgid
}

func referenceResidentKiB(pid int) int64 {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return 0
	}
	pages, _ := strconv.ParseInt(fields[1], 10, 64)
	return pages * int64(os.Getpagesize()) / 1024
}

func TestProcReadersMatchReference(t *testing.T) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		s1, p1, g1 := statOf(pid)
		s2, p2, g2 := referenceStatOf(pid)
		if s1 == 0 || s2 == 0 {
			continue
		}
		if p1 != p2 || g1 != g2 || !strings.ContainsRune("RSDZTtXxKWPI", rune(s1)) {
			t.Fatalf("statOf(%d) = %c %d %d, reference %c %d %d", pid, s1, p1, g1, s2, p2, g2)
		}
		if residentKiB(pid) < 0 || referenceResidentKiB(pid) < 0 {
			t.Fatalf("negative resident size for %d", pid)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no process checked")
	}
}

func TestStatOfMissingPID(t *testing.T) {
	if s, p, g := statOf(1 << 30); s != 0 || p != 0 || g != 0 {
		t.Fatalf("statOf(missing) = %c %d %d", s, p, g)
	}
}

func TestMembersOfFindsOwnGroup(t *testing.T) {
	_, _, pgid := statOf(os.Getpid())
	for _, m := range membersOf(map[int]bool{pgid: true}) {
		if m.pid == os.Getpid() && m.pgid == pgid {
			return
		}
	}
	t.Fatal("own process not found in own group")
}
