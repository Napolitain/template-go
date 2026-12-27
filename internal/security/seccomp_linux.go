//go:build seccomp

package security

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const useSeccomp = true

func installSeccomp() int {
	// A libseccomp filter rejects unknown architectures. Never load it there.
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return -int(unix.EOPNOTSUPP)
	}
	program := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	result, _, e := unix.Syscall6(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&program)), 0, 0, 0)
	if e != 0 {
		return -int(e)
	}
	// A positive return identifies a thread whose filter could not be synchronized.
	if result != 0 {
		return -int(unix.EBUSY)
	}
	return 1
}
