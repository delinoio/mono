// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guestlisten

import (
	"errors"
	"os"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// forkLockHeldForReading reports whether syscall.ForkLock is held by a reader:
// a writer cannot take it then.
func forkLockHeldForReading() bool {
	if syscall.ForkLock.TryLock() {
		syscall.ForkLock.Unlock()
		return false
	}
	return true
}

func openDevNull(t *testing.T) int {
	t.Helper()
	fd, err := unix.Open("/dev/null", unix.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return fd
}

func fdOpen(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return err == nil
}

func TestCreateCloexecHoldsForkLockAroundCreateAndMark(t *testing.T) {
	var createLocked, markLocked bool
	var created int
	fd, err := createCloexec(func() (int, error) {
		createLocked = forkLockHeldForReading()
		created = openDevNull(t)
		return created, nil
	}, func(fd int) error {
		markLocked = forkLockHeldForReading()
		return setCloseOnExec(fd)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if fd != created {
		t.Fatalf("fd = %d, want %d", fd, created)
	}
	if !createLocked || !markLocked {
		t.Fatalf("ForkLock held for reading: create=%v mark=%v, want both true", createLocked, markLocked)
	}
	if forkLockHeldForReading() {
		t.Fatal("ForkLock still held after createCloexec returned")
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatal("descriptor is not close-on-exec")
	}
}

func TestCreateCloexecMarkFailureClosesDescriptor(t *testing.T) {
	markErr := errors.New("fcntl failed")
	var created int
	fd, err := createCloexec(func() (int, error) {
		created = openDevNull(t)
		return created, nil
	}, func(int) error { return markErr })
	if !errors.Is(err, markErr) {
		t.Fatalf("err = %v, want %v", err, markErr)
	}
	if fd != -1 {
		t.Fatalf("fd = %d, want -1", fd)
	}
	if fdOpen(created) {
		unix.Close(created)
		t.Fatal("descriptor still open after a failed mark")
	}
	if forkLockHeldForReading() {
		t.Fatal("ForkLock still held after a failed mark")
	}
}

func TestCreateCloexecCreateFailureSkipsMark(t *testing.T) {
	createErr := unix.EAGAIN
	marked := false
	fd, err := createCloexec(func() (int, error) { return -1, createErr }, func(int) error {
		marked = true
		return nil
	})
	if !errors.Is(err, createErr) {
		t.Fatalf("err = %v, want %v", err, createErr)
	}
	if fd != -1 || marked {
		t.Fatalf("fd = %d, marked = %v; want -1, false", fd, marked)
	}
	if forkLockHeldForReading() {
		t.Fatal("ForkLock still held after a failed create")
	}
}

func requireVsockSocket(t *testing.T) {
	t.Helper()

	// Keep the unmarked probe descriptor out of children started by os/exec.
	syscall.ForkLock.RLock()
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0)
	if err == nil {
		unix.Close(fd)
	}
	syscall.ForkLock.RUnlock()

	if err == nil {
		return
	}
	if reason := rawVsockSocketUnavailableReason(err); reason != "" {
		t.Skipf("raw AF_VSOCK stream socket %s: %v", reason, err)
	}
	t.Fatalf("open raw AF_VSOCK stream socket: %v", err)
}

func rawVsockSocketUnavailableReason(err error) string {
	switch err {
	case unix.EAFNOSUPPORT, unix.EPROTONOSUPPORT, unix.ESOCKTNOSUPPORT, unix.EOPNOTSUPP:
		return "unsupported"
	case unix.ENODEV:
		return "device unavailable"
	case unix.EACCES, unix.EPERM:
		return "denied"
	default:
		return ""
	}
}

func TestRawVsockSocketUnavailableReason(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{name: "available"},
		{name: "unsupported address family", err: unix.EAFNOSUPPORT, want: "unsupported"},
		{name: "unsupported protocol", err: unix.EPROTONOSUPPORT, want: "unsupported"},
		{name: "unsupported socket type", err: unix.ESOCKTNOSUPPORT, want: "unsupported"},
		{name: "unsupported operation", err: unix.EOPNOTSUPP, want: "unsupported"},
		{name: "missing device", err: unix.ENODEV, want: "device unavailable"},
		{name: "access denied", err: unix.EACCES, want: "denied"},
		{name: "operation denied", err: unix.EPERM, want: "denied"},
		{name: "unexpected I/O error", err: unix.EIO},
		// socket(2) takes no device path.
		{name: "unexpected missing path", err: unix.ENOENT},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := rawVsockSocketUnavailableReason(tt.err); got != tt.want {
				t.Errorf("reason for %v = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

func TestSocketCloexec(t *testing.T) {
	requireVsockSocket(t)
	fd, err := socketCloexec()
	if err != nil {
		t.Fatalf("socketCloexec: %v", err)
	}
	defer unix.Close(fd)
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	if err != nil {
		t.Fatalf("read listener socket descriptor flags: %v", err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatal("listener socket is not close-on-exec")
	}
}

// fakeRawConn is a syscall.RawConn whose Read runs the callback with a fixed
// descriptor and calls it again after each false return, as the runtime does
// after a readiness wait. When readErr is set, Read returns it after the first
// false return instead of calling the callback again.
type fakeRawConn struct {
	callbacks int
	readErr   error
}

func (f *fakeRawConn) Control(func(uintptr)) error    { return errors.New("unused") }
func (f *fakeRawConn) Write(func(uintptr) bool) error { return errors.New("unused") }
func (f *fakeRawConn) Read(fn func(uintptr) bool) error {
	for {
		f.callbacks++
		if fn(0) {
			return nil
		}
		if f.readErr != nil {
			return f.readErr
		}
	}
}

type acceptResult struct {
	fd   int
	peer unix.Sockaddr
	err  error
}

// stubAccept makes acceptNonblock return results in order and reports the
// number of calls through the returned counter.
func stubAccept(t *testing.T, results ...acceptResult) *int {
	t.Helper()
	orig := acceptNonblock
	t.Cleanup(func() { acceptNonblock = orig })
	calls := 0
	acceptNonblock = func(int) (int, unix.Sockaddr, error) {
		if calls >= len(results) {
			t.Fatalf("acceptNonblock called %d times, want at most %d", calls+1, len(results))
		}
		r := results[calls]
		calls++
		return r.fd, r.peer, r.err
	}
	return &calls
}

func newFakeListener(raw *fakeRawConn) *vsockListener {
	return &vsockListener{raw: raw, addr: &VsockAddr{CID: unix.VMADDR_CID_ANY, Port: 5000}}
}

func TestAcceptRetriesTransientErrorsWithoutReadinessWait(t *testing.T) {
	for _, tt := range []struct {
		name string
		errs []error
	}{
		{name: "EINTR then ECONNABORTED", errs: []error{unix.EINTR, unix.ECONNABORTED}},
		{name: "ECONNABORTED then EINTR", errs: []error{unix.ECONNABORTED, unix.EINTR}},
		{name: "wrapped transient errors", errs: []error{
			&os.SyscallError{Syscall: "accept", Err: unix.EINTR},
			&os.SyscallError{Syscall: "accept", Err: unix.ECONNABORTED},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var results []acceptResult
			for _, err := range tt.errs {
				results = append(results, acceptResult{fd: -1, err: err})
			}
			results = append(results, acceptResult{fd: openDevNull(t), peer: &unix.SockaddrVM{CID: 2, Port: 5000}})
			calls := stubAccept(t, results...)
			raw := &fakeRawConn{}
			conn, err := newFakeListener(raw).Accept()
			if err != nil {
				t.Fatalf("Accept: %v", err)
			}
			defer conn.Close()
			if got := conn.RemoteAddr().String(); got != "2:5000" {
				t.Errorf("RemoteAddr = %q, want %q", got, "2:5000")
			}
			if *calls != 3 {
				t.Errorf("accept calls = %d, want 3", *calls)
			}
			if raw.callbacks != 1 {
				t.Errorf("callback invocations = %d, want 1", raw.callbacks)
			}
		})
	}
}

func TestAcceptWaitsForReadinessAfterEAGAIN(t *testing.T) {
	for _, transient := range []error{unix.ECONNABORTED, unix.EINTR} {
		t.Run(transient.Error(), func(t *testing.T) {
			calls := stubAccept(t,
				acceptResult{fd: -1, err: transient},
				acceptResult{fd: -1, err: unix.EAGAIN},
				acceptResult{fd: openDevNull(t), peer: &unix.SockaddrVM{CID: 3, Port: 7}},
			)
			raw := &fakeRawConn{}
			conn, err := newFakeListener(raw).Accept()
			if err != nil {
				t.Fatalf("Accept: %v", err)
			}
			defer conn.Close()
			if got := conn.RemoteAddr().String(); got != "3:7" {
				t.Errorf("RemoteAddr = %q, want %q", got, "3:7")
			}
			if *calls != 3 {
				t.Errorf("accept calls = %d, want 3", *calls)
			}
			if raw.callbacks != 2 {
				t.Errorf("callback invocations = %d, want 2", raw.callbacks)
			}
		})
	}
}

func TestAcceptReturnsTerminalErrorsWithoutRetry(t *testing.T) {
	for _, terminal := range []error{unix.EINVAL, unix.EMFILE, unix.ENFILE, unix.EBADF} {
		t.Run(terminal.Error(), func(t *testing.T) {
			calls := stubAccept(t, acceptResult{fd: -1, err: terminal})
			raw := &fakeRawConn{}
			conn, err := newFakeListener(raw).Accept()
			if conn != nil {
				conn.Close()
				t.Fatal("Accept returned a connection with a terminal error")
			}
			if !errors.Is(err, terminal) {
				t.Fatalf("Accept error = %v, want %v", err, terminal)
			}
			if *calls != 1 || raw.callbacks != 1 {
				t.Errorf("accept calls = %d, callbacks = %d; want 1, 1", *calls, raw.callbacks)
			}
		})
	}
}

func TestAcceptReturnsRawReadError(t *testing.T) {
	calls := stubAccept(t, acceptResult{fd: -1, err: unix.EAGAIN})
	raw := &fakeRawConn{readErr: os.ErrClosed}
	conn, err := newFakeListener(raw).Accept()
	if conn != nil {
		conn.Close()
		t.Fatal("Accept returned a connection after a raw read error")
	}
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Accept error = %v, want %v", err, os.ErrClosed)
	}
	if *calls != 1 {
		t.Errorf("accept calls = %d, want 1", *calls)
	}
}
