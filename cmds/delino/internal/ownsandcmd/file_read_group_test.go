// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownsandcmd

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func fileGID(t *testing.T, info os.FileInfo) int {
	t.Helper()
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("no Stat_t in %T", info.Sys())
	}
	return int(st.Gid)
}

// otherGroup returns a group of the current user that differs from the group
// that the filesystem gives to a new file in dir, or skips the test.
func otherGroup(t *testing.T, dir string) int {
	t.Helper()
	probe := filepath.Join(dir, "probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(probe)
	if err != nil {
		t.Fatal(err)
	}
	creationGID := fileGID(t, info)
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	groups = append(groups, os.Getegid())
	i := slices.IndexFunc(groups, func(gid int) bool { return gid != creationGID })
	if i == -1 {
		t.Skip("requires a group other than the group that the filesystem gives to new files")
	}
	return groups[i]
}

func TestFileReadKeepsDestinationGroup(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	gid := otherGroup(t, dir)
	real := filepath.Join(dir, "real")
	if err := os.WriteFile(real, []byte("previous contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(real, -1, gid); err != nil {
		t.Fatalf("set destination group: %v", err)
	}
	if err := os.Chmod(real, 0o640); err != nil {
		t.Fatalf("set destination mode: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	// The first download goes through the link, the second to the path itself.
	for _, to := range []string{link, real} {
		if err := os.WriteFile(real, []byte("previous contents"), 0o640); err != nil {
			t.Fatal(err)
		}
		if res := r.run("file", "read", "--to", to, r.f.sb, "/tmp/x"); res.code != 0 {
			t.Fatalf("read --to %s: %+v", to, res)
		}
		info, err := os.Stat(real)
		if err != nil {
			t.Fatal(err)
		}
		if got := fileGID(t, info); got != gid {
			t.Errorf("--to %s: destination group = %d, want %d", to, got, gid)
		}
		if got := info.Mode().Perm(); got != 0o640 {
			t.Errorf("--to %s: destination mode = %04o, want 0640", to, got)
		}
		if data, err := os.ReadFile(real); err != nil || string(data) != "downloaded contents" {
			t.Errorf("--to %s: destination contents = %q, %v", to, data, err)
		}
		if info, err := os.Lstat(link); err != nil || info.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("--to %s: the download replaced the symbolic link: %v", to, err)
		}
		if entries := mustReadDir(t, dir); !slices.Equal(entries, []string{"link", "real"}) {
			t.Errorf("--to %s: unexpected directory entries: %v", to, entries)
		}
	}
}

// groupOnlyInfo reports a fixed group ID in place of the real one.
type groupOnlyInfo struct {
	os.FileInfo
	gid uint32
}

func (i groupOnlyInfo) Sys() any {
	st := *i.FileInfo.Sys().(*syscall.Stat_t)
	st.Gid = i.gid
	return &st
}

// foreignGroup returns a group ID that differs from stageGID and that the
// process may not select for a file, or skips the test. The probe changes the
// group of a scratch file in dir, so that the test never depends on an
// assumption about privileges: a process with CAP_CHOWN, a user-namespace
// mapping, or root can select any group, and the probe succeeds for it.
func foreignGroup(t *testing.T, dir string, stageGID int) int {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	groups = append(groups, os.Getegid(), stageGID)
	foreign := 1
	for slices.Contains(groups, foreign) {
		foreign++
	}
	scratch, err := os.Create(filepath.Join(dir, "scratch"))
	if err != nil {
		t.Fatal(err)
	}
	defer scratch.Close()
	switch err := scratch.Chown(-1, foreign); {
	case err == nil:
		t.Skipf("the process can set group %d, so the denial cannot be observed", foreign)
	case !errors.Is(err, syscall.EPERM):
		t.Skipf("cannot establish the denial precondition for group %d: %v", foreign, err)
	}
	return foreign
}

func TestPreserveDownloadGroupFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "stage"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Read the group that the filesystem gave to the staging file, which a
	// setgid directory can make a group other than the primary group.
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	stageGID := fileGID(t, info)

	// The matching-group case needs no privilege.
	t.Run("matching group", func(t *testing.T) {
		if err := preserveDownloadGroup(f, info); err != nil {
			t.Fatalf("preserveDownloadGroup to the current group: %v", err)
		}
		after, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if got := fileGID(t, after); got != stageGID {
			t.Errorf("group = %d, want %d", got, stageGID)
		}
	})

	t.Run("denied change", func(t *testing.T) {
		foreign := foreignGroup(t, dir, stageGID)
		err := preserveDownloadGroup(f, groupOnlyInfo{FileInfo: info, gid: uint32(foreign)})
		if !errors.Is(err, syscall.EPERM) {
			t.Fatalf("preserveDownloadGroup to group %d = %v, want EPERM", foreign, err)
		}
		after, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if got := fileGID(t, after); got != stageGID {
			t.Errorf("group after the denied change = %d, want %d", got, stageGID)
		}
	})
}
