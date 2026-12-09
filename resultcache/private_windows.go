//go:build windows

package resultcache

import (
	"syscall"
	"unsafe"
)

const (
	sddlRevision1         = 1
	seFileObject          = 1
	daclSecurityInfo      = 0x4
	protectedDACLSecurity = 0x80000000
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procSDDLToDescriptor = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procDescriptorDACL   = advapi32.NewProc("GetSecurityDescriptorDacl")
	procSetNamedSecurity = advapi32.NewProc("SetNamedSecurityInfoW")
)

func private(dir string) error {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return err
	}
	sddl, err := syscall.UTF16PtrFromString("D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return err
	}
	var sd uintptr
	if ok, _, e := procSDDLToDescriptor.Call(uintptr(unsafe.Pointer(sddl)), sddlRevision1, uintptr(unsafe.Pointer(&sd)), 0); ok == 0 {
		return e
	}
	defer func() { _, _ = syscall.LocalFree(syscall.Handle(sd)) }()
	var present, defaulted int32
	var dacl uintptr
	if ok, _, e := procDescriptorDACL.Call(sd, uintptr(unsafe.Pointer(&present)), uintptr(unsafe.Pointer(&dacl)), uintptr(unsafe.Pointer(&defaulted))); ok == 0 {
		return e
	}
	name, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	if code, _, _ := procSetNamedSecurity.Call(uintptr(unsafe.Pointer(name)), seFileObject, daclSecurityInfo|protectedDACLSecurity, 0, 0, dacl, 0); code != 0 {
		return syscall.Errno(code)
	}
	return nil
}
