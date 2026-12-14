package local

import (
	"syscall"
	"unsafe"
)

// readProc reads /proc/<pid>/<file> into buf without allocating and returns the bytes read, or nil on error.
func readProc(buf []byte, pid int, file string) []byte {
	var path [48]byte
	n := copy(path[:], "/proc/")
	n += putInt(path[n:], pid)
	path[n] = '/'
	n++
	n += copy(path[n:len(path)-1], file)
	path[n] = 0
	fd, _, errno := syscall.Syscall6(syscall.SYS_OPENAT, ^uintptr(99), uintptr(unsafe.Pointer(&path[0])), syscall.O_RDONLY|syscall.O_CLOEXEC, 0, 0, 0)
	if errno != 0 {
		return nil
	}
	got, err := syscall.Read(int(fd), buf)
	_ = syscall.Close(int(fd))
	if err != nil || got <= 0 {
		return nil
	}
	return buf[:got]
}

func putInt(dst []byte, v int) int {
	if v == 0 {
		dst[0] = '0'
		return 1
	}
	var tmp [20]byte
	i := len(tmp)
	for ; v > 0; v /= 10 {
		i--
		tmp[i] = byte('0' + v%10)
	}
	return copy(dst, tmp[i:])
}

func atoiBytes(b []byte) (int, bool) {
	if len(b) == 0 {
		return 0, false
	}
	v := 0
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		v = v*10 + int(c-'0')
	}
	return v, true
}

// nextField returns the next space-separated field of b and the remainder.
func nextField(b []byte) (field, rest []byte) {
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\n') {
		b = b[1:]
	}
	i := 0
	for i < len(b) && b[i] != ' ' && b[i] != '\n' {
		i++
	}
	return b[:i], b[i:]
}

// procPIDs calls fn with every numeric entry of /proc, reusing buf for the directory reads.
func procPIDs(buf []byte, fn func(pid int)) bool {
	fd, err := syscall.Open("/proc", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer syscall.Close(fd)
	for {
		n, err := syscall.ReadDirent(fd, buf)
		if err != nil || n <= 0 {
			return err == nil
		}
		for off := 0; off < n; {
			reclen := int(buf[off+16]) | int(buf[off+17])<<8
			name := buf[off+19 : off+reclen]
			for i, c := range name {
				if c == 0 {
					name = name[:i]
					break
				}
			}
			if pid, ok := atoiBytes(name); ok {
				fn(pid)
			}
			off += reclen
		}
	}
}
