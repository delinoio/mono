// SPDX-License-Identifier: Apache-2.0

//go:build linux

package ownsandcmd

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// Not parallel: TestDownloadReplacementACLFailureKeepsDestination replaces the
// package-level extended attribute calls, so it is the only serial test here.

// POSIX ACL entry tags and the extended attribute version, from
// include/uapi/linux/posix_acl_xattr.h.
const (
	aclTagUserObj  = 0x01
	aclTagUser     = 0x02
	aclTagGroupObj = 0x04
	aclTagGroup    = 0x08
	aclTagMask     = 0x10
	aclTagOther    = 0x20

	aclUndefinedID = 0xffffffff
	aclXattrV2     = 2

	posixACLDefaultXattr = "system.posix_acl_default"

	// aclSyntheticUID and aclSyntheticGID name entries that need no matching
	// account: the kernel stores the numeric ID without a lookup.
	aclSyntheticUID = 65534
	aclSyntheticGID = 65533
)

type aclEntry struct {
	tag  uint16
	perm uint16
	id   uint32
}

// encodeACL builds the value of a POSIX ACL extended attribute.
func encodeACL(entries ...aclEntry) []byte {
	buf := binary.LittleEndian.AppendUint32(nil, aclXattrV2)
	for _, e := range entries {
		buf = binary.LittleEndian.AppendUint16(buf, e.tag)
		buf = binary.LittleEndian.AppendUint16(buf, e.perm)
		buf = binary.LittleEndian.AppendUint32(buf, e.id)
	}
	return buf
}

// namedACL is an access ACL with a named user and a named group. The mask
// entry decides the group bits of the mode: here rw-, so the mode is 0640 with
// an owner of rw-, which differs from the umask-filtered mode of a new file.
func namedACL() []byte {
	return encodeACL(
		aclEntry{aclTagUserObj, 6, aclUndefinedID},
		aclEntry{aclTagUser, 4, aclSyntheticUID},
		aclEntry{aclTagGroupObj, 4, aclUndefinedID},
		aclEntry{aclTagGroup, 6, aclSyntheticGID},
		aclEntry{aclTagMask, 6, aclUndefinedID},
		aclEntry{aclTagOther, 0, aclUndefinedID},
	)
}

// setACL stores an ACL extended attribute, or skips the test when the
// filesystem of the test directory cannot store ACLs.
func setACL(t *testing.T, path, name string, acl []byte) {
	t.Helper()
	if err := unix.Setxattr(path, name, acl, 0); err != nil {
		if errors.Is(err, unix.EOPNOTSUPP) {
			t.Skipf("the test filesystem cannot store POSIX ACLs: %v", err)
		}
		t.Fatalf("set %s on %s: %v", name, path, err)
	}
}

// readACL returns the access ACL of path, or nil when it has none.
func readACL(t *testing.T, path string) []byte {
	t.Helper()
	buf := make([]byte, 1024)
	n, err := unix.Getxattr(path, posixACLAccessXattr, buf)
	if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.EOPNOTSUPP) {
		return nil
	}
	if err != nil {
		t.Fatalf("read the access ACL of %s: %v", path, err)
	}
	return buf[:n]
}

// aclFixture creates a regular file with the named ACL and a group that
// differs from the creation group when the user has one.
func aclFixture(t *testing.T, dir, name string) (path string, gid int) {
	t.Helper()
	path = filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("previous contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	gid = fileGID(t, info)
	if groups, err := os.Getgroups(); err == nil {
		groups = append(groups, os.Getegid())
		if i := slices.IndexFunc(groups, func(g int) bool { return g != gid }); i != -1 {
			gid = groups[i]
			if err := os.Chown(path, -1, gid); err != nil {
				t.Fatalf("set destination group: %v", err)
			}
		}
	}
	setACL(t, path, posixACLAccessXattr, namedACL())
	return path, gid
}

func TestFileReadKeepsDestinationACL(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	real, gid := aclFixture(t, dir, "real")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	wantACL := readACL(t, real)
	if !bytes.Equal(wantACL, namedACL()) {
		t.Fatalf("fixture ACL = %x, want %x", wantACL, namedACL())
	}
	info, err := os.Stat(real)
	if err != nil {
		t.Fatal(err)
	}
	wantMode := info.Mode().Perm()
	if wantMode != 0o660 {
		t.Fatalf("fixture mode = %04o, want 0660 (the mask)", wantMode)
	}

	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	// The first download goes through the link, the second to the path itself.
	for _, to := range []string{link, real} {
		if res := r.run("file", "read", "--to", to, r.f.sb, "/tmp/x"); res.code != 0 {
			t.Fatalf("read --to %s: %+v", to, res)
		}
		if got := readACL(t, real); !bytes.Equal(got, wantACL) {
			t.Errorf("--to %s: access ACL = %x, want %x", to, got, wantACL)
		}
		info, err := os.Stat(real)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != wantMode {
			t.Errorf("--to %s: mode = %04o, want %04o", to, got, wantMode)
		}
		if got := fileGID(t, info); got != gid {
			t.Errorf("--to %s: group = %d, want %d", to, got, gid)
		}
		if data, err := os.ReadFile(real); err != nil || string(data) != "downloaded contents" {
			t.Errorf("--to %s: contents = %q, %v", to, data, err)
		}
		if info, err := os.Lstat(link); err != nil || info.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("--to %s: the download replaced the symbolic link: %v", to, err)
		}
		if entries := mustReadDir(t, dir); !slices.Equal(entries, []string{"link", "real"}) {
			t.Errorf("--to %s: unexpected directory entries: %v", to, entries)
		}
		// Reset the destination for the second round.
		if err := os.WriteFile(real, []byte("previous contents"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestFileReadWithoutACLKeepsNoACL checks the control case: a destination
// without an access ACL stays without one.
func TestFileReadWithoutACLKeepsNoACL(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dest := filepath.Join(dir, "out")
	if err := os.WriteFile(dest, []byte("previous contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dest, 0o640); err != nil {
		t.Fatal(err)
	}
	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	if res := r.run("file", "read", "--to", dest, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if got := readACL(t, dest); got != nil {
		t.Errorf("access ACL = %x, want none", got)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Errorf("mode = %04o, want 0640", got)
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "downloaded contents" {
		t.Errorf("contents = %q, %v", data, err)
	}
}

// TestFileReadDropsInheritedDefaultACL checks that a destination without an
// access ACL does not gain the named entries that the staging file inherits
// from the default ACL of the directory.
func TestFileReadDropsInheritedDefaultACL(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dest := filepath.Join(dir, "out")
	// Create the destination first, so that it does not inherit the default.
	if err := os.WriteFile(dest, []byte("previous contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	setACL(t, dir, posixACLDefaultXattr, encodeACL(
		aclEntry{aclTagUserObj, 7, aclUndefinedID},
		aclEntry{aclTagUser, 7, aclSyntheticUID},
		aclEntry{aclTagGroupObj, 5, aclUndefinedID},
		aclEntry{aclTagMask, 7, aclUndefinedID},
		aclEntry{aclTagOther, 0, aclUndefinedID},
	))
	if readACL(t, dest) != nil {
		t.Fatal("the destination fixture has an access ACL")
	}
	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	if res := r.run("file", "read", "--to", dest, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read --to: %+v", res)
	}
	if got := readACL(t, dest); got != nil {
		t.Errorf("access ACL = %x, want none", got)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %04o, want 0600", got)
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "downloaded contents" {
		t.Errorf("contents = %q, %v", data, err)
	}
}

func TestDownloadReplacementACLFailureKeepsDestination(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	forced := errors.New("forced failure")
	for name, fail := range map[string]func(){
		"read": func() {
			getDownloadACL = func(string) ([]byte, error) { return nil, forced }
		},
		"apply": func() {
			setDownloadACL = func(*os.File, []byte) error { return forced }
		},
		"apply EPERM": func() {
			setDownloadACL = func(*os.File, []byte) error { return syscall.EPERM }
		},
	} {
		t.Run(name, func(t *testing.T) {
			origGet, origSet := getDownloadACL, setDownloadACL
			t.Cleanup(func() { getDownloadACL, setDownloadACL = origGet, origSet })

			dir := t.TempDir()
			dest, _ := aclFixture(t, dir, "out.txt")
			wantACL := readACL(t, dest)
			before, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}

			fail()
			if d, err := openDownloadTarget(context.Background(), dest); err == nil {
				_ = d.finish(errors.New("cleanup"))
				t.Fatal("openDownloadTarget succeeded, want the forced failure")
			}
			if b, _ := os.ReadFile(dest); string(b) != "previous contents" {
				t.Fatalf("destination = %q, want the original contents", b)
			}
			if got := readACL(t, dest); !bytes.Equal(got, wantACL) {
				t.Fatalf("destination ACL = %x, want %x", got, wantACL)
			}
			after, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}
			if after.Mode() != before.Mode() || fileGID(t, after) != fileGID(t, before) {
				t.Fatalf("destination mode/group = %v/%d, want %v/%d", after.Mode(), fileGID(t, after), before.Mode(), fileGID(t, before))
			}
			if entries := mustReadDir(t, dir); !slices.Equal(entries, []string{"out.txt"}) {
				t.Fatalf("directory entries = %v, want only the destination", entries)
			}
		})
	}
}

// TestDownloadReplacementRemoveInheritedACLFailure checks the failure of the
// removal that a destination without an ACL triggers.
func TestDownloadReplacementRemoveInheritedACLFailure(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	orig := removeDownloadACL
	t.Cleanup(func() { removeDownloadACL = orig })
	removeDownloadACL = func(*os.File) error { return syscall.EIO }

	dir := t.TempDir()
	dest := filepath.Join(dir, "out.txt")
	if err := os.WriteFile(dest, []byte("previous contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := openDownloadTarget(context.Background(), dest); err == nil {
		_ = d.finish(errors.New("cleanup"))
		t.Fatal("openDownloadTarget succeeded, want the forced failure")
	}
	if b, _ := os.ReadFile(dest); string(b) != "previous contents" {
		t.Fatalf("destination = %q, want the original contents", b)
	}
	if entries := mustReadDir(t, dir); !slices.Equal(entries, []string{"out.txt"}) {
		t.Fatalf("directory entries = %v, want only the destination", entries)
	}
}
