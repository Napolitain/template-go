// Package security applies the greeting program's Linux permissions.
package security

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

//go:generate env CGO_ENABLED=1 go run -tags seccompgen ../../tools/seccomp

// Set this to false to skip Landlock. Seccomp is separately opt-in via -tags seccomp.
const useLandlock = true

// The first two fields of Linux's landlock_ruleset_attr.
type ruleset struct {
	files   uint64
	network uint64
}

func policy(abi int) ruleset {
	// All filesystem rights through ABI 8. No exceptions for this greeting.
	r := ruleset{files: (1 << 16) - 1, network: unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP}
	if abi >= 9 {
		r.files |= 1 << 16 // RESOLVE_UNIX
	}
	if abi >= 10 {
		r.network |= 1<<2 | 1<<3 // UDP bind and connect/send
	}
	return r
}

func landlockABI() int {
	version, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return -int(e)
	}
	return int(version)
}

// Keep the kernel calls separate so failure paths can be tested without
// changing the test runner's permissions.
type kernel struct {
	prepare  func() unix.Errno
	create   func(ruleset) (int, unix.Errno)
	restrict func(int) unix.Errno
	filter   func() int
}

func noNewPrivileges() unix.Errno {
	_, _, e := unix.Syscall6(unix.SYS_PRCTL, unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0, 0)
	return e
}

func createRuleset(r ruleset) (int, unix.Errno) {
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r), 0)
	return int(fd), e
}

func restrictThreads(fd int) unix.Errno {
	_, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(fd), unix.LANDLOCK_RESTRICT_SELF_TSYNC, 0)
	return e
}

func (k kernel) landlock(abi int) int {
	if !useLandlock {
		return 0
	}
	if abi < 1 {
		return abi
	}
	// The Go runtime starts threads before main. A thread-local policy would
	// disappear as soon as the scheduler moved this goroutine to another worker.
	if abi < 8 {
		return -int(unix.EOPNOTSUPP)
	}
	fd, e := k.create(policy(abi))
	if e != 0 {
		return -int(e)
	}
	defer func() { _ = unix.Close(fd) }()
	if e := k.restrict(fd); e != 0 {
		return -int(e)
	}
	return 1
}

func (k kernel) install(abi int) (int, int) {
	if (useLandlock && abi >= 8) || useSeccomp {
		if e := k.prepare(); e != 0 {
			ll, filter := 0, 0
			if useLandlock {
				ll = -int(e)
			}
			if useSeccomp {
				filter = -int(e)
			}
			return ll, filter
		}
	}
	return k.landlock(abi), k.filter()
}

func (k kernel) apply(abi int, report io.Writer) {
	// Keep no_new_privs and the two installation calls on the same thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	landlock, seccomp := k.install(abi)
	if os.Getenv("TEMPLATE_SECURITY_DIAGNOSTICS") == "1" {
		_, _ = fmt.Fprintf(report, "security: landlock_abi=%d landlock=%d seccomp=%d\n", abi, landlock, seccomp)
	}
}

// Apply requests process-wide protection at startup. Other callers of the
// greeting package keep their own permissions.
func Apply() {
	k := kernel{prepare: noNewPrivileges, create: createRuleset, restrict: restrictThreads, filter: installSeccomp}
	k.apply(landlockABI(), os.Stderr)
}
