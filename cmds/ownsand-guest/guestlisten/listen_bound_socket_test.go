// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guestlisten

import (
	"errors"
	"net"
	"os"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// The tests of listenLiteralAt also run on Linux, which binds the staging path
// as a regular file and publishes "@name" as a literal hard link. Only the
// standard library reads "@name" as an abstract address there, so the tests
// dial "./@name".

// replaceWithSocket puts the socket of another listener at path, and returns
// that listener.
func replaceWithSocket(t *testing.T, path string) net.Listener {
	t.Helper()
	other, err := net.Listen("unix", "other.sock")
	if err != nil {
		t.Fatal(err)
	}
	other.(*net.UnixListener).SetUnlinkOnClose(false)
	t.Cleanup(func() { _ = other.Close() })
	if err := os.Rename("other.sock", path); err != nil {
		t.Fatal(err)
	}
	return other
}

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

func TestListenLiteralAtKeepsSocketSwappedDuringSetup(t *testing.T) {
	t.Chdir(t.TempDir())
	const address = "@g.sock"
	var replacement os.FileInfo
	afterUnixBind = func() {
		replaceWithSocket(t, address)
		info, err := os.Lstat(address)
		if err != nil {
			t.Fatal(err)
		}
		replacement = info
	}
	t.Cleanup(func() { afterUnixBind = nil })

	// Listen takes the literal path only on macOS.
	listen := listenLiteralAt
	if runtime.GOOS == "darwin" {
		listen = func(address string) (net.Listener, error) { return Listen("unix://" + address) }
	}
	l, err := listen(address)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	current, err := os.Lstat(address)
	if err != nil || !os.SameFile(replacement, current) {
		t.Fatalf("replacement socket after Close = %v, want kept", err)
	}
	conn, err := net.DialTimeout("unix", "./"+address, unixProbeTimeout)
	if err != nil {
		t.Fatalf("connect to the replacement: %v", err)
	}
	_ = conn.Close()
}

func TestListenLiteralAtPublishesBoundSocket(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("@dir", 0o700); err != nil {
		t.Fatal(err)
	}
	addresses := []string{"@g.sock"}
	if runtime.GOOS == "darwin" {
		// Linux reads the staging path below "@dir" as an abstract address.
		addresses = append(addresses, "@dir/g.sock")
	}
	for _, address := range addresses {
		// The second pass checks that the address can be bound again.
		for range 2 {
			l, err := listenLiteralAt(address)
			if err != nil {
				t.Fatalf("listen on %s: %v", address, err)
			}
			if got := l.Addr().String(); got != address {
				t.Errorf("Addr() = %q, want %q", got, address)
			}
			accepted := make(chan error, 1)
			go func() {
				conn, err := l.Accept()
				if err == nil {
					err = conn.Close()
				}
				accepted <- err
			}()
			conn, err := net.DialTimeout("unix", "./"+address, unixProbeTimeout)
			if err != nil {
				_ = l.Close()
				t.Fatalf("connect to %s: %v", address, err)
			}
			_ = conn.Close()
			if err := <-accepted; err != nil {
				t.Fatalf("accept on %s: %v", address, err)
			}
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(address); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Lstat(%q) after Close = %v, want not exist", address, err)
			}
		}
	}
	// No staging directory remains.
	if got := entryNames(t, "."); !slices.Equal(got, []string{"@dir"}) {
		t.Errorf("entries = %q", got)
	}
	if got := entryNames(t, "@dir"); len(got) != 0 {
		t.Errorf("entries of @dir = %q", got)
	}
}

func TestListenLiteralAtNeverReplacesAnEntry(t *testing.T) {
	t.Chdir(t.TempDir())
	const address = "@g.sock"
	if err := os.WriteFile(address, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenLiteralAt(address); !errors.Is(err, ErrAddressInUse) {
		t.Fatalf("err = %v, want ErrAddressInUse", err)
	}
	if got, err := os.ReadFile(address); err != nil || string(got) != "other" {
		t.Fatalf("entry = %q %v, want kept", got, err)
	}
	if got := entryNames(t, "."); !slices.Equal(got, []string{address}) {
		t.Errorf("entries = %q", got)
	}

	_, err := listenLiteralAt("@missing/g.sock")
	if !errors.Is(err, ErrBindFailed) || !errors.Is(err, syscall.ENOENT) || strings.Contains(err.Error(), "missing") {
		t.Fatalf("err = %v, want a path-free ErrBindFailed with ENOENT", err)
	}
}

// TestListenLiteralAtRejectsTooLongAddress uses an address that does not fit
// in a unix socket address while its staging path does, so only the address
// itself can fail the start.
func TestListenLiteralAtRejectsTooLongAddress(t *testing.T) {
	t.Chdir(t.TempDir())
	maxAddressLen := len(syscall.RawSockaddrUnix{}.Path)
	// Listen takes the literal path only on macOS.
	listen := listenLiteralAt
	if runtime.GOOS == "darwin" {
		listen = func(address string) (net.Listener, error) { return Listen("unix://" + address) }
	}
	// The shortest rejected length and a longer one.
	for _, length := range []int{maxAddressLen, maxAddressLen + 20} {
		address := "@" + strings.Repeat("a", length-1)
		l, err := listen(address)
		if err == nil {
			_ = l.Close()
			t.Fatalf("listen on a %d byte address succeeded", length)
		}
		if !errors.Is(err, ErrBindFailed) || !errors.Is(err, syscall.EINVAL) || strings.Contains(err.Error(), address) {
			t.Fatalf("err = %v, want a path-free ErrBindFailed with EINVAL", err)
		}
		if _, err := os.Lstat(address); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Lstat of the %d byte address = %v, want not exist", length, err)
		}
	}
	// No socket or staging directory remains. Listen keeps the lock files.
	for _, name := range entryNames(t, ".") {
		if !strings.HasSuffix(name, unixLockSuffix) {
			t.Errorf("unexpected entry %q", name)
		}
	}

	// The longest address that fits still works.
	address := "@" + strings.Repeat("b", maxAddressLen-2)
	l, err := listen(address)
	if err != nil {
		t.Fatalf("listen on a %d byte address: %v", len(address), err)
	}
	defer func() { _ = l.Close() }()
	if runtime.GOOS == "darwin" {
		conn, err := net.DialTimeout("unix", address, unixProbeTimeout)
		if err != nil {
			t.Fatalf("connect to a %d byte address: %v", len(address), err)
		}
		_ = conn.Close()
	}
}

// TestListenLiteralAtLongPathLeavesSocket uses an address that fits in a unix
// socket address while its staging path does not.
func TestListenLiteralAtLongPathLeavesSocket(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS binds a literal file for a leading @ without the staging directory")
	}
	t.Chdir(t.TempDir())
	dir := "@" + strings.Repeat("d", len(syscall.RawSockaddrUnix{}.Path)-7)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	address := dir + "/g"
	for range 2 {
		l, err := Listen("unix://" + address)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		// The listener cannot prove that the file is its own, so it stays,
		// and the next start removes it as stale.
		if info, err := os.Lstat(address); err != nil || info.Mode().Type() != os.ModeSocket {
			t.Fatalf("socket file after Close = %v, want kept", err)
		}
	}
}
