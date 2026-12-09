//go:build windows

package resultcache_test

import (
	"syscall"
	"testing"
	"unsafe"
)

const accessAllowedACE = 0

type accessList struct {
	_     [4]byte
	count uint16
	_     uint16
}

type aceHeader struct {
	kind byte
	_    byte
	size uint16
}

var procNamedSecurity = syscall.NewLazyDLL("advapi32.dll").NewProc("GetNamedSecurityInfoW")

func assertPrivate(t *testing.T, path string) {
	t.Helper()
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me, err := user.User.Sid.String()
	if err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	var dacl *accessList
	var sd uintptr
	if code, _, _ := procNamedSecurity.Call(uintptr(unsafe.Pointer(name)), 1, 0x4, 0, 0, uintptr(unsafe.Pointer(&dacl)), 0, uintptr(unsafe.Pointer(&sd))); code != 0 {
		t.Fatalf("read the access list of %s: %v", path, syscall.Errno(code))
	}
	defer func() { _, _ = syscall.LocalFree(syscall.Handle(sd)) }()
	if dacl == nil || dacl.count == 0 {
		t.Fatalf("%s has no access list entry, so it is open to everyone or to no one", path)
	}
	ace := unsafe.Add(unsafe.Pointer(dacl), unsafe.Sizeof(*dacl))
	for range dacl.count {
		h := (*aceHeader)(ace)
		if h.kind != accessAllowedACE {
			t.Errorf("%s has an access list entry of type %d, want only grants to the current user", path, h.kind)
		} else if sid, err := (*syscall.SID)(unsafe.Add(ace, 8)).String(); err != nil || sid != me {
			t.Errorf("%s grants access to %s (%v), want only the current user %s", path, sid, err, me)
		}
		ace = unsafe.Add(ace, h.size)
	}
}
