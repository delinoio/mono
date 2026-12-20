// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin

package processrt

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestNewSocketDirectoryModeUnderUmask checks that the private socket
// directory keeps mode 0700 under umasks that mask owner bits, and that a
// socket in it can be bound and reached.
func TestNewSocketDirectoryModeUnderUmask(t *testing.T) {
	// Not parallel: the umask is process-wide.
	for _, mask := range []int{0o077, 0o277, 0o177} {
		t.Run(fmt.Sprintf("umask%04o", mask), func(t *testing.T) {
			// Create the parent before the mask changes: under a mask such as
			// 0277 the parent itself would get mode 0500 and newSocket could
			// not create its directory in it, which hides the code under test.
			// A short TMPDIR keeps the socket path below the macOS limit.
			t.Setenv("TMPDIR", shortTempDir(t))
			old := syscall.Umask(mask)
			// Registered right after the change, so that the restore runs on
			// every failure path and before the cleanups above it.
			t.Cleanup(func() { syscall.Umask(old) })

			address, dir, err := newSocket("")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			if want := filepath.Join(dir, "g.sock"); address != want {
				t.Fatalf("address = %q, want %q", address, want)
			}
			info, err := os.Lstat(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != 0o700 {
				t.Fatalf("socket directory has mode %o, want 700", got)
			}
			listener, err := net.Listen("unix", address)
			if err != nil {
				t.Fatalf("listen on the socket: %v", err)
			}
			defer listener.Close()
			// The socket file gets the mode 0666 minus the umask, and macOS
			// connect needs write permission on it: a mask such as 0277
			// leaves mode 0500 and denies even the owner. That mode is not
			// part of what newSocket guarantees (the 0700 directory is what
			// keeps other users out), so the fixture makes the file
			// connectable and the dial below checks that the directory
			// leaves the socket reachable.
			if err := os.Chmod(address, 0o600); err != nil {
				t.Fatalf("make the socket file connectable: %v", err)
			}
			conn, err := net.Dial("unix", address)
			if err != nil {
				t.Fatalf("connect to the socket: %v", err)
			}
			conn.Close()
		})
	}
}

// TestNewSocketFailureRemovesDirectory checks that a path that is too long
// reports the limit and leaves no socket directory behind.
func TestNewSocketFailureRemovesDirectory(t *testing.T) {
	// Not parallel: it sets TMPDIR for the process.
	parent := shortTempDir(t)
	long := filepath.Join(parent, strings.Repeat("d", maxSocketPath))
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Skipf("cannot create a long directory: %v", err)
	}
	t.Setenv("TMPDIR", long)
	if _, _, err := newSocket(""); err == nil || !strings.Contains(err.Error(), "unix socket path limit") {
		t.Fatalf("newSocket error = %v, want the path limit error", err)
	}
	entries, err := os.ReadDir(long)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("socket directory remains after the failure: %v", entries)
	}
}

// TestNewSocketNamesCreatedDirectory checks that the returned directory is
// the directory that MkdirTemp created, for a TMPDIR that a lexical
// conversion resolves to another directory than the kernel does (a symlink
// followed by "..") and for a relative TMPDIR, also when the working
// directory is reached through a symlink.
func TestNewSocketNamesCreatedDirectory(t *testing.T) {
	// Not parallel: it sets TMPDIR (and the working directory) for the process.
	root := shortTempDir(t)
	physical := filepath.Join(root, "a", "x")
	if err := os.MkdirAll(physical, 0o700); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(root, "a", "b")
	if err := os.Mkdir(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	// root/link points to root/a/b, so root/link/../x is root/a/x for the
	// kernel but root/x for a lexical clean, and root/x does not exist.
	link := filepath.Join(root, "link")
	if err := os.Symlink(deep, link); err != nil {
		t.Fatal(err)
	}
	// alias is a symlink to root: a working directory below it is not
	// resolved in $PWD, as /tmp is on macOS.
	alias := root + "-alias"
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(alias) })
	wantParent, err := filepath.EvalSymlinks(physical)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		tmpdir string
		chdir  string
	}{
		{name: "symlink then parent element", tmpdir: link + "/../x"},
		{name: "relative", tmpdir: filepath.Join("a", "x"), chdir: root},
		{name: "relative below a symlinked working directory", tmpdir: filepath.Join("a", "x"), chdir: alias},
		{name: "relative symlink then parent element", tmpdir: "link/../x", chdir: root},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.chdir != "" {
				// Restores the working directory when the subtest ends.
				t.Chdir(tc.chdir)
			}
			t.Setenv("TMPDIR", tc.tmpdir)
			address, dir, err := newSocket("")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			if !filepath.IsAbs(dir) {
				t.Fatalf("socket directory %q is not absolute", dir)
			}
			if want := filepath.Join(dir, "g.sock"); address != want {
				t.Fatalf("address = %q, want %q", address, want)
			}
			info, err := os.Lstat(dir)
			if err != nil {
				t.Fatalf("the returned socket directory does not exist: %v", err)
			}
			if got := info.Mode().Perm(); got != 0o700 {
				t.Fatalf("socket directory has mode %o, want 700", got)
			}
			// The directory is the one that MkdirTemp created below the
			// physical parent, not a lexically cleaned look-alike.
			if got := filepath.Dir(dir); got != wantParent {
				t.Fatalf("socket directory parent = %q, want %q", got, wantParent)
			}
			entries, err := os.ReadDir(physical)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || filepath.Join(wantParent, entries[0].Name()) != dir {
				t.Fatalf("created directories in %q = %v, want only %q", physical, entries, dir)
			}
			listener, err := net.Listen("unix", address)
			if err != nil {
				t.Fatalf("listen on the socket: %v", err)
			}
			listener.Close()
			// Cleanup of the returned directory removes the created one.
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if entries, err := os.ReadDir(physical); err != nil || len(entries) != 0 {
				t.Fatalf("created directory remains after cleanup: %v, %v", entries, err)
			}
		})
	}
}

// shortTempDir returns a new short directory that the test removes.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mgs-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
