package security

import (
	"bytes"
	"errors"
	"log"
	"os"
	"os/exec"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

func TestABIBoundaries(t *testing.T) {
	for _, tc := range []struct {
		abi            int
		files, network uint64
	}{{8, 65535, 3}, {9, 131071, 3}, {10, 131071, 15}, {99, 131071, 15}} {
		if got := policy(tc.abi); got.files != tc.files || got.network != tc.network {
			t.Errorf("wrong rights for ABI %d: %+v", tc.abi, got)
		}
	}
	if got := (kernel{}).landlock(-int(unix.ENOSYS)); got != -int(unix.ENOSYS) {
		t.Errorf("unavailable kernel: %d", got)
	}
	for _, abi := range []int{1, 7} {
		if got := (kernel{}).landlock(abi); got != -int(unix.EOPNOTSUPP) {
			t.Errorf("thread-local ABI %d returned %d", abi, got)
		}
	}
}

type installation struct {
	abi                       int
	prepare, create, restrict unix.Errno
	want                      int
}

func (tc installation) duplicate(t *testing.T, r ruleset) (int, unix.Errno) {
	t.Helper()
	if r != policy(tc.abi) {
		t.Fatalf("ABI %d rights: %+v", tc.abi, r)
	}
	if tc.create != 0 {
		return -1, tc.create
	}
	dup, err := unix.Dup(unix.Stdout)
	if err != nil {
		t.Fatal(err)
	}
	return dup, 0
}

func (tc installation) check(t *testing.T) {
	t.Helper()
	fd := -1
	prepared := false
	k := kernel{
		prepare: func() unix.Errno { prepared = true; return tc.prepare },
		create: func(r ruleset) (int, unix.Errno) {
			dup, code := tc.duplicate(t, r)
			fd = dup
			return fd, code
		},
		restrict: func(ruleFD int) unix.Errno {
			if fd < 0 || ruleFD != fd {
				t.Fatal("wrong ruleset descriptor")
			}
			return tc.restrict
		},
		filter: func() int { return 1 },
	}
	got, filter := k.install(tc.abi)
	if prepared != (useSeccomp || tc.abi >= 8) || got != tc.want {
		t.Fatalf("ABI %d prepared=%t result=%d, want %d", tc.abi, prepared, got, tc.want)
	}
	if tc.prepare == 0 && filter != 1 {
		t.Fatal("second layer skipped")
	}
	if fd >= 0 && !errors.Is(unix.Fstat(fd, &unix.Stat_t{}), unix.EBADF) {
		t.Fatal("ruleset descriptor leaked")
	}
}

func TestInstall(t *testing.T) {
	const blocked = -int(unix.EPERM)
	for _, tc := range []installation{
		{8, 0, 0, 0, 1},
		{8, unix.EPERM, 0, 0, blocked},
		{8, 0, unix.ENOSYS, 0, -int(unix.ENOSYS)},
		{10, 0, 0, unix.EACCES, -int(unix.EACCES)},
		{7, 0, 0, 0, -int(unix.EOPNOTSUPP)},
	} {
		tc.check(t)
	}
}

func TestReport(t *testing.T) {
	k := kernel{
		prepare: func() unix.Errno { return unix.EPERM },
		filter:  func() int { return 0 },
	}
	for _, value := range []string{"0", "1", "true"} {
		t.Setenv("TEMPLATE_SECURITY_DIAGNOSTICS", value)
		var report bytes.Buffer
		k.apply(8, &report)
		want := ""
		if value == "1" {
			want = "security: landlock_abi=8 landlock=-1 seccomp=0\n"
			if useSeccomp {
				want = "security: landlock_abi=8 landlock=-1 seccomp=-1\n"
			}
		}
		if report.String() != want {
			t.Errorf("got %q, want %q", report.String(), want)
		}
	}
}

func TestInvalidRequests(t *testing.T) {
	if landlockABI() == 0 {
		t.Fatal("missing ABI result")
	}
	if _, e := createRuleset(ruleset{}); e == 0 {
		t.Fatal("empty ruleset accepted")
	}
	if restrictThreads(-1) == 0 {
		t.Fatal("invalid ruleset accepted")
	}
}

// A restricted child cannot create the test runner's temporary coverage
// files. Keep the runner and its output in the unrestricted parent.
func TestMain(m *testing.M) {
	if os.Getenv("TEST_SECURITY_CHILD") == "yes" {
		if err := checkPermissions(); err != nil {
			log.Fatal(err)
		}
		return
	}
	os.Exit(m.Run())
}

func TestPermissions(t *testing.T) {
	for _, value := range []string{"0", "1"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPermissions$")
		cmd.Env = append(os.Environ(), "TEST_SECURITY_CHILD=yes", "TEMPLATE_SECURITY_DIAGNOSTICS="+value)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("child: %v\n%s", err, output)
		}
		if bytes.Contains(output, []byte("security: landlock_abi=")) != (value == "1") {
			t.Fatalf("unexpected diagnostics: %s", output)
		}
	}
}

func checkPermissions() error {
	dir, err := os.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	abi := landlockABI()
	done := make(chan error)
	ready, resume := make(chan struct{}), make(chan struct{})
	// Exercise a different, already existing OS thread after installation.
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		close(ready)
		<-resume
		done <- fileAccess(abi)
	}()
	<-ready
	Apply()
	close(resume)
	if err := <-done; err != nil {
		return err
	}
	if err := fileAccess(abi); err != nil {
		return err
	}
	if _, err := dir.Stat(); err != nil {
		return err
	}
	if err := checkBind(unix.SOCK_STREAM, abi >= 8); err != nil {
		return err
	}
	return checkBind(unix.SOCK_DGRAM, abi >= 10)
}

func fileAccess(abi int) error {
	file, err := os.Open(".")
	if err == nil {
		_ = file.Close()
	}
	if abi >= 8 && useLandlock {
		if !errors.Is(err, unix.EACCES) {
			return errors.New("Landlock did not deny a directory read")
		}
		return nil
	}
	return err
}

func checkBind(kind int, restricted bool) error {
	fd, err := unix.Socket(unix.AF_INET, kind, 0)
	if useSeccomp && (runtime.GOARCH == "arm64" || runtime.GOARCH == "amd64") {
		if !errors.Is(err, unix.EPERM) {
			return errors.New("seccomp did not deny socket creation")
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	err = unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}})
	if restricted && useLandlock {
		if !errors.Is(err, unix.EACCES) {
			return errors.New("Landlock did not deny binding to a port")
		}
		return nil
	}
	return err
}
