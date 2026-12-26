// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package ownsandcmd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// Not parallel: TestDownloadReplacementACLFailureKeepsDestination replaces the
// package-level ACL calls, so it is the only serial test here.

// aclDir is a temporary directory whose ACLs are removed again, so that
// entries that deny delete do not stop the cleanup of the test.
func aclDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() {
		if out, err := exec.Command("/bin/chmod", "-RN", dir).CombinedOutput(); err != nil {
			t.Errorf("remove the test ACLs: %v: %s", err, out)
		}
	})
	return dir
}

// chmodACL changes the ACL of path with chmod(1), as a user does.
func chmodACL(t *testing.T, path string, args ...string) {
	t.Helper()
	out, err := exec.Command("/bin/chmod", append(args, path)...).CombinedOutput()
	if err != nil {
		t.Fatalf("chmod %v %s: %v: %s", args, path, err, out)
	}
}

// listACL returns the entries of the ACL of path as ls(1) prints them, in
// their order.
func listACL(t *testing.T, path string) []string {
	t.Helper()
	out, err := exec.Command("/bin/ls", "-lde", path).Output()
	if err != nil {
		t.Fatalf("ls -lde %s: %v", path, err)
	}
	return strings.Split(strings.TrimRight(string(out), "\n"), "\n")[1:]
}

// rawACL returns the kauth_filesec of path, or nil when it has no ACL.
func rawACL(t *testing.T, path string) []byte {
	t.Helper()
	acl, err := getDownloadACL(path)
	if err != nil {
		t.Fatalf("read the ACL of %s: %v", path, err)
	}
	return acl
}

func writeDestination(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "out")
	if err := os.WriteFile(path, []byte("previous contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

// assertDestination checks the contents, mode, group and the only directory
// entries after a download.
func assertDestination(t *testing.T, path, contents string, gid int, entries ...string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Errorf("mode = %04o, want 0640", got)
	}
	if got := fileGID(t, info); got != gid {
		t.Errorf("group = %d, want %d", got, gid)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != contents {
		t.Errorf("contents = %q, %v, want %q", data, err, contents)
	}
	if got := mustReadDir(t, filepath.Dir(path)); !slices.Equal(got, entries) {
		t.Errorf("directory entries = %v, want %v", got, entries)
	}
}

func download(t *testing.T, to string) result {
	t.Helper()
	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	return r.run("file", "read", "--to", to, r.f.sb, "/tmp/x")
}

func TestFileReadKeepsDestinationACL(t *testing.T) {
	t.Parallel()

	for name, entries := range map[string][][]string{
		// The inserted positions give an order that is not the canonical one,
		// and +ai marks an entry as inherited.
		"ordered entries with flags": {
			{"+a", "group:everyone allow read,readattr"},
			{"+a#", "1", "user:_www deny write,append"},
			{"+ai#", "2", "group:staff allow read,execute"},
		},
		"denies write": {
			{"+a", "group:everyone deny write,append,writeattr,writeextattr,writesecurity"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := aclDir(t)
			real := writeDestination(t, dir)
			gid := otherGroup(t, t.TempDir())
			if err := os.Chown(real, -1, gid); err != nil {
				t.Fatalf("set destination group: %v", err)
			}
			for _, args := range entries {
				chmodACL(t, real, args...)
			}
			// The staging file inherits this entry. The ACL of the
			// destination must replace it, not add to it.
			chmodACL(t, dir, "+a", "user:_spotlight allow read,file_inherit")
			link := filepath.Join(dir, "link")
			if err := os.Symlink(real, link); err != nil {
				t.Fatal(err)
			}
			wantList, wantRaw := listACL(t, real), rawACL(t, real)
			if len(wantList) != len(entries) {
				t.Fatalf("fixture ACL = %q, want %d entries", wantList, len(entries))
			}

			// The first download goes through the link, the second to the
			// path itself.
			for _, to := range []string{link, real} {
				if res := download(t, to); res.code != 0 {
					t.Fatalf("read --to %s: %+v", to, res)
				}
				if got := listACL(t, real); !slices.Equal(got, wantList) {
					t.Errorf("--to %s: ACL = %q, want %q", to, got, wantList)
				}
				if got := rawACL(t, real); !bytes.Equal(got, wantRaw) {
					t.Errorf("--to %s: ACL = %x, want %x", to, got, wantRaw)
				}
				assertDestination(t, real, "downloaded contents", gid, "link", "out")
				if info, err := os.Lstat(link); err != nil || info.Mode()&fs.ModeSymlink == 0 {
					t.Errorf("--to %s: the download replaced the symbolic link: %v", to, err)
				}
			}
		})
	}
}

// TestFileReadDropsInheritedACL checks that a destination without an ACL does
// not gain the entries that the staging file inherits from its directory, also
// when those entries deny the delete that publishing the file needs.
func TestFileReadDropsInheritedACL(t *testing.T) {
	t.Parallel()

	for name, entry := range map[string]string{
		"allow":       "group:everyone allow read,write,file_inherit",
		"deny delete": "group:everyone deny delete,file_inherit,only_inherit",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := aclDir(t)
			// Create the destination first, so that it inherits nothing.
			dest := writeDestination(t, dir)
			chmodACL(t, dir, "+a", entry)
			info, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}
			if res := download(t, dest); res.code != 0 {
				t.Fatalf("read --to: %+v", res)
			}
			if got := listACL(t, dest); len(got) != 0 {
				t.Errorf("ACL = %q, want none", got)
			}
			assertDestination(t, dest, "downloaded contents", fileGID(t, info), "out")
		})
	}
}

// TestFileReadDenyDeleteDestination checks a destination that macOS does not
// let a rename replace. The staging file has the same entry by then, and the
// CLI must still remove it.
func TestFileReadDenyDeleteDestination(t *testing.T) {
	t.Parallel()

	dir := aclDir(t)
	dest := writeDestination(t, dir)
	chmodACL(t, dest, "+a", "group:everyone deny delete")
	want := listACL(t, dest)
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	res := download(t, dest)
	if res.code == 0 || !strings.Contains(res.stderr, "permission denied") {
		t.Fatalf("read --to: %+v, want a permission error", res)
	}
	if got := listACL(t, dest); !slices.Equal(got, want) {
		t.Errorf("ACL = %q, want %q", got, want)
	}
	assertDestination(t, dest, "previous contents", fileGID(t, info), "out")
}

// TestDownloadACLReadFailureIsNotAbsence checks that an ACL that the system
// does not let the user read is a failure, not a file without an ACL.
func TestDownloadACLReadFailureIsNotAbsence(t *testing.T) {
	t.Parallel()

	dest := writeDestination(t, aclDir(t))
	if acl, err := getDownloadACL(dest); err != nil || acl != nil {
		t.Fatalf("ACL of a new file = %x, %v, want none", acl, err)
	}
	chmodACL(t, dest, "+a", "group:everyone deny readsecurity")
	if acl, err := getDownloadACL(dest); !errors.Is(err, unix.EACCES) {
		t.Fatalf("ACL = %x, %v, want EACCES", acl, err)
	}
}

func TestParseFilesecAttribute(t *testing.T) {
	t.Parallel()

	// answer builds a getattrlist answer with filesec behind the reference.
	answer := func(filesec []byte) []byte {
		b := binary.NativeEndian.AppendUint32(nil, uint32(attrReturnedSize+attrReferenceSize+len(filesec)))
		for _, group := range []uint32{unix.ATTR_CMN_EXTENDED_SECURITY, 0, 0, 0, 0} {
			b = binary.NativeEndian.AppendUint32(b, group)
		}
		b = binary.NativeEndian.AppendUint32(b, attrReferenceSize)
		b = binary.NativeEndian.AppendUint32(b, uint32(len(filesec)))
		return append(b, filesec...)
	}
	badMagic := emptyFilesec()
	badMagic[0] ^= 0xff
	missingEntry := emptyFilesec()
	binary.NativeEndian.PutUint32(missingEntry[36:], 1)

	for name, buf := range map[string][]byte{
		"short":         make([]byte, 4),
		"zero length":   make([]byte, attrReturnedSize),
		"truncated":     answer(emptyFilesec())[:attrReturnedSize+attrReferenceSize],
		"bad magic":     answer(badMagic),
		"missing entry": answer(missingEntry),
	} {
		if got, err := parseFilesecAttribute(buf); err == nil {
			t.Errorf("%s: parseFilesecAttribute = %x, nil, want an error", name, got)
		}
	}
	if got, err := parseFilesecAttribute(answer(emptyFilesec())); err != nil || got != nil {
		t.Errorf("no ACL: parseFilesecAttribute = %x, %v, want nil, nil", got, err)
	}
}

func TestDownloadReplacementACLFailureKeepsDestination(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	forced := errors.New("forced failure")
	for name, tc := range map[string]struct {
		// hasACL gives the destination an ACL, so that the CLI applies it;
		// without one the CLI removes the inherited ACL instead.
		hasACL bool
		fail   func()
	}{
		"read": {true, func() {
			getDownloadACL = func(string) ([]byte, error) { return nil, forced }
		}},
		"apply": {true, func() {
			setDownloadACL = func(*os.File, []byte) error { return forced }
		}},
		"apply EPERM": {true, func() {
			setDownloadACL = func(*os.File, []byte) error { return syscall.EPERM }
		}},
		"remove inherited": {false, func() {
			removeDownloadACL = func(*os.File) error { return syscall.EIO }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := aclDir(t)
			dest := writeDestination(t, dir)
			if tc.hasACL {
				chmodACL(t, dest, "+a", "group:everyone allow read")
			}
			// The staging file inherits an entry that denies its removal.
			chmodACL(t, dir, "+a", "group:everyone deny delete,file_inherit,only_inherit")
			want := listACL(t, dest)
			info, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}

			get, set, remove := getDownloadACL, setDownloadACL, removeDownloadACL
			restore := func() { getDownloadACL, setDownloadACL, removeDownloadACL = get, set, remove }
			t.Cleanup(restore)
			tc.fail()
			res := download(t, dest)
			restore()
			if res.code == 0 || !strings.Contains(res.stderr, "access control list") {
				t.Fatalf("read --to: %+v, want the forced failure", res)
			}

			if got := listACL(t, dest); !slices.Equal(got, want) {
				t.Errorf("ACL = %q, want %q", got, want)
			}
			assertDestination(t, dest, "previous contents", fileGID(t, info), "out")
		})
	}
}
