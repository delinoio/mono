// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cases := []struct {
		spec string
		want Spec
		ok   bool
	}{
		{"vsock://:1024", Spec{Scheme: SchemeVsock, Port: 1024}, true},
		{"vsock://52", Spec{Scheme: SchemeVsock, Port: 52}, true},
		{"vsock://:4294967294", Spec{Scheme: SchemeVsock, Port: 4294967294}, true},
		{"unix:///run/g.sock", Spec{Scheme: SchemeUnix, Address: "/run/g.sock"}, true},
		{"hvsock://00000400-facb-11e6-bd58-64006a7986d3", Spec{Scheme: SchemeHvsock, Address: "00000400-facb-11e6-bd58-64006a7986d3"}, true},
		{"tcp://127.0.0.1:0", Spec{Scheme: SchemeTCP, Address: "127.0.0.1:0"}, true},
		{"tcp://127.0.0.2:65535", Spec{Scheme: SchemeTCP, Address: "127.0.0.2:65535"}, true},
		{"tcp://[::1]:0", Spec{Scheme: SchemeTCP, Address: "[::1]:0"}, true},
		{"tcp://[::ffff:127.0.0.1]:0", Spec{Scheme: SchemeTCP, Address: "[::ffff:127.0.0.1]:0"}, true},
		{"udp://x", Spec{}, false},
		{"plain", Spec{}, false},
	}
	for _, c := range cases {
		got, err := Parse(c.spec)
		if (err == nil) != c.ok || (c.ok && got != c.want) {
			t.Errorf("Parse(%q) = %+v, %v", c.spec, got, err)
		}
	}
	for _, port := range []string{"0", "x", "4294967295", "4294967296"} {
		spec := "vsock://:" + port
		want := fmt.Sprintf("guestlisten: invalid vsock port %q", port)
		if got, err := Parse(spec); got != (Spec{}) || err == nil || err.Error() != want {
			t.Errorf("Parse(%q) = %+v, %v, want empty spec and %q", spec, got, err, want)
		}
	}
	if DefaultSpec != "vsock://:1024" {
		t.Fatalf("default spec %q", DefaultSpec)
	}
}

func TestParseRejectsReservedUnixSuffix(t *testing.T) {
	for _, spec := range []string{
		"unix:///run/g.sock.lock",
		"unix:///run/g.lock",
		"unix://g.lock",
		"unix://.lock",
		"unix:///run/g.sock.LOCK",
		`unix://C:\run\g.lock`,
	} {
		if got, err := Parse(spec); got != (Spec{}) || !errors.Is(err, ErrAddressReserved) {
			t.Errorf("Parse(%q) = %+v, %v, want ErrAddressReserved", spec, got, err)
		}
		if _, err := Listen(spec); !errors.Is(err, ErrAddressReserved) {
			t.Errorf("Listen(%q) error = %v, want ErrAddressReserved", spec, err)
		}
	}
	if err := ErrAddressReserved; strings.Contains(err.Error(), "/") {
		t.Errorf("error %q contains a path", err)
	}
	for _, spec := range []string{"unix:///run/g.lock/sock", "unix:///run/g.locked", "unix:///run/lock", "unix:///run/g.sock"} {
		if _, err := Parse(spec); err != nil {
			t.Errorf("Parse(%q) = %v, want success", spec, err)
		}
	}
	if runtime.GOOS == "linux" {
		if _, err := Parse("unix://@g.sock.lock"); err != nil {
			t.Errorf("abstract address with .lock suffix: %v", err)
		}
	}
}

// A listener on "g.sock" leaves the sidecar "g.sock.lock". A second start at
// that name must fail at parse, before any lock or probe, and leave the first
// listener serving.
func TestListenUnixSidecarNameCannotBeAnAddress(t *testing.T) {
	// Bind through a relative name: an absolute t.TempDir() path exceeds the
	// 104-byte sockaddr_un limit on macOS. dir stays for the path-leak check.
	dir := t.TempDir()
	t.Chdir(dir)
	path := "g.sock"
	first, err := Listen("unix://" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	_, err = Listen("unix://" + path + unixLockSuffix)
	if !errors.Is(err, ErrAddressReserved) {
		t.Fatalf("second listen error = %v, want ErrAddressReserved", err)
	}
	if strings.Contains(err.Error(), dir) {
		t.Fatalf("error %q contains the path", err)
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("first listener stopped serving: %v", err)
	}
	_ = conn.Close()
}

func TestParseRejectsInvalidTCPAddress(t *testing.T) {
	t.Parallel()

	for _, address := range []string{
		":0",
		"0.0.0.0:0",
		"[::]:0",
		"[::ffff:0.0.0.0]:0",
		"192.0.2.1:0",
		"[2001:db8::1]:0",
		"[::ffff:192.0.2.1]:0",
		"localhost:0",
		"127.0.0.999:0",
		"::1:0",
		"127.0.0.1",
		"127.0.0.1:",
		"127.0.0.1:65536",
	} {
		spec := "tcp://" + address
		const want = "guestlisten: TCP test listener requires a loopback IP address and a numeric port"
		if got, err := Parse(spec); got != (Spec{}) || err == nil || err.Error() != want {
			t.Errorf("Parse(%q) = %+v, %v, want empty spec and %q", spec, got, err, want)
		}
	}
}

// Not parallel: t.Chdir changes the process working directory.
func TestListenUnixRemovesStaleSocket(t *testing.T) {
	// A short relative path: a unix socket path under a deep TMPDIR can
	// exceed the 108-byte limit.
	const path = "g.sock"
	// Each subtest owns its fixture, so it passes when selected alone with
	// -run, not only after its sibling ran.
	t.Run("first", func(t *testing.T) {
		t.Chdir(t.TempDir())
		serveListenUnixLeavingSocket(t, path)
		requireSocketEntry(t, path)
	})
	t.Run("replacement", func(t *testing.T) {
		t.Chdir(t.TempDir())
		// Leave a stale socket behind like a crashed helper would, then
		// require that Listen replaces it and serves on the same path.
		serveListenUnixLeavingSocket(t, path)
		requireSocketEntry(t, path)
		serveListenUnixLeavingSocket(t, path)
	})
}

// serveListenUnixLeavingSocket listens on path through Listen, requires one
// connection to be answered and then stops the listener without unlinking the
// socket file, as a crashed helper would leave it.
func serveListenUnixLeavingSocket(t *testing.T, path string) {
	t.Helper()
	l, err := Listen("unix://" + path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	defer func() {
		l.Close()
		<-done
	}()
	// Keep the socket file after the deferred Close.
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err == nil {
			defer c.Close()
			c.Write([]byte("x"))
		}
	}()
	requireAnswers(t, path)
}

func requireSocketEntry(t *testing.T, path string) {
	t.Helper()
	if info, err := os.Lstat(path); err != nil || info.Mode().Type() != os.ModeSocket {
		t.Fatalf("stale socket file missing: %v", err)
	}
}

func TestListenUnixKeepsNonSocketEntries(t *testing.T) {
	checkListenUnixKeepsNonSocketEntries(t, os.Symlink, nil)
}

// TestListenUnixKeepsNonSocketEntriesWithoutSymlinks forces the symlink
// fixture setup to fail, as on Windows hosts without symlink privileges, and
// verifies that the file and directory checks still run while only the link
// check is skipped.
func TestListenUnixKeepsNonSocketEntriesWithoutSymlinks(t *testing.T) {
	failSymlink := func(string, string) error { return errors.New("symlink unsupported") }
	var ran []string
	checkListenUnixKeepsNonSocketEntries(t, failSymlink, &ran)
	if got, want := strings.Join(ran, ","), "keep,dir"; got != want {
		t.Fatalf("subtests that ran = %q, want %q", got, want)
	}
}

// checkListenUnixKeepsNonSocketEntries verifies that Listen refuses to remove
// a regular file, a directory and a symlink. Each entry runs in its own
// subtest with its own fixture, so an unsupported symlink skips only the link
// subtest. When ran is non-nil, it receives the names of the subtests that
// completed their fixture setup.
func checkListenUnixKeepsNonSocketEntries(t *testing.T, symlink func(oldname, newname string) error, ran *[]string) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("keep", []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	setups := []struct {
		name  string
		setup func() error
	}{
		{"keep", func() error { return nil }},
		{"dir", func() error { return os.Mkdir("dir", 0o700) }},
		{"link", func() error { return symlink("keep", "link") }},
	}
	for _, tc := range setups {
		name := tc.name
		t.Run(name, func(t *testing.T) {
			if err := tc.setup(); err != nil {
				if name == "link" {
					t.Skipf("symlink unsupported: %v", err)
				}
				t.Fatal(err)
			}
			if ran != nil {
				*ran = append(*ran, name)
			}
			_, err := Listen("unix://" + name)
			if !errors.Is(err, ErrAddressOccupied) {
				t.Fatalf("%s: err = %v", name, err)
			}
			if strings.Contains(err.Error(), name) {
				t.Fatalf("%s: error contains the path: %v", name, err)
			}
			if _, statErr := os.Lstat(name); statErr != nil {
				t.Fatalf("%s was removed: %v", name, statErr)
			}
		})
	}
	if got, err := os.ReadFile("keep"); err != nil || string(got) != "data" {
		t.Fatalf("keep content %q %v", got, err)
	}
}

func TestListenUnixAbstractAddress(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("abstract unix addresses exist on Linux and Windows only")
	}
	t.Chdir(t.TempDir())
	name := fmt.Sprintf("ownsand-guest-test-%d", os.Getpid())
	// A regular file with the abstract name must stay untouched.
	if err := os.WriteFile("@"+name, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := Listen("unix://@" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	requireFile := func() {
		t.Helper()
		if got, err := os.ReadFile("@" + name); err != nil || string(got) != "data" {
			t.Fatalf("file content %q %v", got, err)
		}
	}
	requireFile()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	requireFile()
	// Only Windows keeps a sidecar lock file for an abstract address.
	_, err = os.Lstat("@" + name + unixLockSuffix)
	if runtime.GOOS == "windows" && err != nil {
		t.Fatalf("abstract listener sidecar check = %v, want a file", err)
	}
	if runtime.GOOS == "linux" && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("abstract listener sidecar check = %v, want no file", err)
	}
}

func TestHvsockNotImplemented(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows guests implement Hyper-V sockets; see hvsock_windows_test.go")
	}
	if _, err := Listen("hvsock://00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("hvsock: %v", err)
	}
}

// serveOnce accepts connections on l until it closes and answers each with
// one byte.
func serveOnce(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		c.Write([]byte("x"))
		c.Close()
	}
}

// fixtureIOTimeout bounds every dial and read the fixtures make, so a
// listener that accepts and never answers fails the test with a diagnostic
// instead of hanging until the package timeout.
const fixtureIOTimeout = 5 * time.Second

// answerFromListener dials the unix socket at path and reads the one-byte
// answer, bounding both the dial and the read by timeout. It closes the
// connection before it returns and reports failures as errors so that its own
// failing path can be tested.
func answerFromListener(path string, timeout time.Duration) error {
	c, err := net.DialTimeout("unix", path, timeout)
	if err != nil {
		return fmt.Errorf("dial the live listener: %w", err)
	}
	defer c.Close()
	if err := c.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return fmt.Errorf("set the read deadline: %w", err)
	}
	buf := make([]byte, 1)
	if _, err := c.Read(buf); err != nil || buf[0] != 'x' {
		return fmt.Errorf("live listener answer %q %w", buf, err)
	}
	return nil
}

func requireAnswers(t *testing.T, path string) {
	t.Helper()
	if err := answerFromListener(path, fixtureIOTimeout); err != nil {
		t.Fatal(err)
	}
}

// Not parallel: t.Chdir changes the process working directory.
func TestAnswerFromListenerTimesOutOnStalledListener(t *testing.T) {
	// Bind through a short relative name: an absolute path under a deep TMPDIR
	// can exceed the sockaddr_un limit (108 bytes on Linux, 104 on macOS).
	t.Chdir(t.TempDir())
	const path = "s.sock"
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// The listener accepts, never replies and reports when the client closes.
	closed := make(chan struct{})
	go func() {
		c, err := l.Accept()
		if err != nil {
			close(closed)
			return
		}
		defer c.Close()
		// Read returns only when the client closes (EOF) or fails.
		c.Read(make([]byte, 1))
		close(closed)
	}()
	start := time.Now()
	err = answerFromListener(path, 100*time.Millisecond)
	if err == nil {
		t.Fatal("a stalled listener must fail the answer check")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("want a deadline error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("stalled listener took %v, want a bounded wait", elapsed)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the client connection was not closed after the timeout")
	}
}

func TestListenUnixPreservesLiveListener(t *testing.T) {
	t.Chdir(t.TempDir())
	path := "g.sock"
	first, err := Listen("unix://" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	go serveOnce(first)
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}

	second, err := Listen("unix://" + path)
	if err == nil {
		second.Close()
		t.Fatal("a second listener took the path of a live listener")
	}
	if !errors.Is(err, ErrAddressInUse) {
		t.Fatalf("err = %v, want ErrAddressInUse", err)
	}
	if strings.Contains(err.Error(), path) {
		t.Fatalf("error contains the path: %v", err)
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("socket file was replaced: %v", err)
	}
	requireAnswers(t, path)
}

func TestListenUnixRecoversAfterLiveListenerEnds(t *testing.T) {
	t.Chdir(t.TempDir())
	path := "g.sock"
	first, err := Listen("unix://" + path)
	if err != nil {
		t.Fatal(err)
	}
	// Close the first listener on early failure too, so serveOnce leaves
	// Accept; the explicit Close below runs first and a second Close is harmless.
	t.Cleanup(func() { _ = first.Close() })
	go serveOnce(first)
	if l, err := Listen("unix://" + path); err == nil {
		l.Close()
		t.Fatal("live listener lost its path")
	}
	// A crashed helper leaves its socket file behind.
	first.(*net.UnixListener).SetUnlinkOnClose(false)
	first.Close()
	second, err := Listen("unix://" + path)
	if err != nil {
		t.Fatalf("stale socket was not recovered: %v", err)
	}
	defer second.Close()
	go serveOnce(second)
	requireAnswers(t, path)
}

func TestListenUnixBindErrorOmitsPath(t *testing.T) {
	t.Chdir(t.TempDir())
	// The parent directory does not exist, so the pre-bind cleanup passes
	// and the bind itself fails.
	const spec = "unix://no-such-dir-secret/guest-secret.sock"
	l, err := Listen(spec)
	if err == nil {
		l.Close()
		t.Fatal("bind in a missing directory succeeded")
	}
	if !errors.Is(err, ErrBindFailed) {
		t.Fatalf("err = %v, want ErrBindFailed", err)
	}
	if runtime.GOOS == "windows" {
		// Winsock reports a bind in a missing directory with an error number
		// (for example "dead network") that does not map to os.ErrNotExist,
		// so only require that the original OS error number and its text
		// are kept.
		var errno syscall.Errno
		if !errors.As(err, &errno) {
			t.Fatalf("err = %v does not keep the OS cause", err)
		}
		if !strings.HasSuffix(err.Error(), ": "+errno.Error()) {
			t.Fatalf("err = %v does not carry the text of the OS cause %v", err, errno)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v does not keep the OS cause", err)
	}
	for _, leak := range []string{"no-such-dir-secret", "guest-secret", ".sock"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("error contains %q: %v", leak, err)
		}
	}
	if !strings.Contains(err.Error(), "bind unix socket") {
		t.Fatalf("error does not name the operation: %v", err)
	}
}

func TestBindErrorMapsAddressInUse(t *testing.T) {
	err := bindError(&net.OpError{Op: "listen", Net: "unix", Addr: &net.UnixAddr{Name: "secret.sock", Net: "unix"}, Err: os.NewSyscallError("bind", syscall.EADDRINUSE)})
	if !errors.Is(err, ErrAddressInUse) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("err = %v", err)
	}
}

func TestIsAddrInUse(t *testing.T) {
	winsock := os.NewSyscallError("bind", windowsAddrInUse)
	for _, tc := range []struct {
		name string
		err  error
		goos string
		want bool
	}{
		{"EADDRINUSE on linux", syscall.EADDRINUSE, "linux", true},
		{"EADDRINUSE on windows", syscall.EADDRINUSE, "windows", true},
		{"Winsock 10048 on windows", winsock, "windows", true},
		{"wrapped Winsock 10048 on windows", &net.OpError{Op: "listen", Net: "unix", Err: winsock}, "windows", true},
		{"Winsock 10048 on linux", winsock, "linux", false},
		{"Winsock 10048 on darwin", winsock, "darwin", false},
		{"other errno on windows", os.NewSyscallError("bind", syscall.Errno(10013)), "windows", false},
		{"non-errno error on windows", errors.New("other"), "windows", false},
	} {
		if got := isAddrInUse(tc.err, tc.goos); got != tc.want {
			t.Errorf("%s: isAddrInUse = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBindErrorWinsockAddrInUseOnWindowsOnly(t *testing.T) {
	err := bindError(&net.OpError{Op: "listen", Net: "unix", Addr: &net.UnixAddr{Name: "secret.sock", Net: "unix"}, Err: os.NewSyscallError("bind", windowsAddrInUse)})
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error exposes the path: %v", err)
	}
	if runtime.GOOS == "windows" {
		if !errors.Is(err, ErrAddressInUse) {
			t.Fatalf("err = %v, want ErrAddressInUse", err)
		}
		return
	}
	if !errors.Is(err, ErrBindFailed) || errors.Is(err, ErrAddressInUse) {
		t.Fatalf("err = %v, want ErrBindFailed", err)
	}
}

func TestListenUnixProbeFailureKeepsSocketFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the mode bits of a socket file do not restrict a connection on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores the socket file permission")
	}
	t.Chdir(t.TempDir())
	path := "g.sock"
	first, err := Listen("unix://" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	go serveOnce(first)
	if err := os.Chmod(path, 0); err != nil {
		t.Skipf("chmod unsupported: %v", err)
	}
	// connect(2) on a unix socket needs write permission, so the probe
	// fails with EACCES, which does not prove the file stale.
	l, err := Listen("unix://" + path)
	if err == nil {
		l.Close()
		t.Fatal("listener replaced a socket file that the probe could not check")
	}
	if !errors.Is(err, ErrProbeFailed) || strings.Contains(err.Error(), path) {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Lstat(path); statErr != nil {
		t.Fatalf("socket file removed: %v", statErr)
	}
}

// bindLiteralAt binds a socket file at path through the standard library,
// keeps the file after Close (as Close does for a path with a leading "@"),
// and returns the listener that unlinkingListener builds for goos. Linux
// binds "@name" as an abstract address, so the tests that run on Linux bind a
// regular relative path and let unlinkingListener treat it like the literal
// "@" path of another platform.
func bindLiteralAt(t *testing.T, path, goos string) net.Listener {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	return unlinkingListenerAt(l, path, goos)
}

// unlinkingListenerAt calls unlinkingListener with the "@"-prefixed address
// that the file at path stands for in a test: unlinkingListener only reads the
// address for its prefix check and for the path of the file.
func unlinkingListenerAt(l net.Listener, path, goos string) net.Listener {
	wrapped := unlinkingListener(l, "@"+path, goos)
	if lal, ok := wrapped.(*literalAtListener); ok {
		// The test file lives at path, not at "@"+path.
		lal.path = path
		info, err := os.Lstat(path)
		if err != nil {
			panic(err)
		}
		lal.bound = info
	}
	return wrapped
}

func TestUnlinkingListenerRemovesSocketFileOnClose(t *testing.T) {
	t.Chdir(t.TempDir())
	const path = "g.sock"
	l := bindLiteralAt(t, path, "darwin")
	if _, ok := l.(*literalAtListener); !ok {
		t.Fatalf("listener type = %T, want *literalAtListener", l)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode().Type() != os.ModeSocket {
		t.Fatalf("socket file missing while open: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat after Close = %v, want not exist", err)
	}
	// A second Close reports the closed listener like the standard library
	// does and removes nothing else.
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err == nil || !errors.Is(err, net.ErrClosed) {
		t.Fatalf("second Close = %v, want net.ErrClosed", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "keep" {
		t.Fatalf("entry after second Close = %q %v, want kept", got, err)
	}
}

func TestUnlinkingListenerKeepsReplacedEntry(t *testing.T) {
	t.Chdir(t.TempDir())
	const path = "g.sock"
	l := bindLiteralAt(t, path, "darwin")
	// Another process replaces the socket file with a regular file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "other" {
		t.Fatalf("replaced entry = %q %v, want kept", got, err)
	}
}

func TestUnlinkingListenerHonorsSetUnlinkOnClose(t *testing.T) {
	t.Chdir(t.TempDir())
	const path = "g.sock"
	l := bindLiteralAt(t, path, "darwin")
	l.(interface{ SetUnlinkOnClose(bool) }).SetUnlinkOnClose(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode().Type() != os.ModeSocket {
		t.Fatalf("socket file after Close without unlink = %v", err)
	}
}

func TestUnlinkingListenerLeavesOtherListenersAlone(t *testing.T) {
	t.Chdir(t.TempDir())
	l, err := net.Listen("unix", "g.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	for _, tc := range []struct {
		name    string
		l       net.Listener
		address string
		goos    string
	}{
		{"linux abstract", l, "@name", "linux"},
		{"windows abstract", l, "@name", "windows"},
		{"absolute path", l, "/tmp/g.sock", "darwin"},
		{"relative path", l, "g.sock", "darwin"},
		{"not a unix listener", tcp, "@name", "darwin"},
	} {
		if got := unlinkingListener(tc.l, tc.address, tc.goos); got != tc.l {
			t.Errorf("%s: unlinkingListener wrapped the listener (%T)", tc.name, got)
		}
	}
}

// TestListenUnixAtPathRemovedOnClose binds the relative path "@name" on macOS,
// where it is a literal file name, and checks that Close removes the file.
// Linux and Windows bind the same address as an abstract address with no file.
func TestListenUnixAtPathRemovedOnClose(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS binds a literal file for a leading @; Linux and Windows bind an abstract address")
	}
	// A short relative path: a unix socket path under a deep TMPDIR can
	// exceed the sockaddr_un limit (104 bytes on macOS).
	t.Chdir(t.TempDir())
	const path = "@g.sock"
	l, err := Listen("unix://" + path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		l.Close()
		t.Fatalf("socket file missing while open: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat(%q) after Close = %v, want not exist", path, err)
	}
	// The sidecar lock file stays by design.
	if _, err := os.Lstat(path + unixLockSuffix); err != nil {
		t.Fatalf("sidecar after Close = %v, want kept", err)
	}
	// A second start finds nothing stale and binds again.
	l2, err := Listen("unix://" + path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l2.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat(%q) after second Close = %v, want not exist", path, err)
	}
}
