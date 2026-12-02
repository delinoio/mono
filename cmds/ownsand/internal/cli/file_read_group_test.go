// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package cli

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

func TestPreserveDownloadGroupFailure(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root can set any group")
	}
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "stage"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	groups = append(groups, os.Getegid())
	// Pick a group that the user is not a member of.
	var foreign uint32
	for gid := uint32(1); ; gid++ {
		if !slices.Contains(groups, int(gid)) {
			foreign = gid
			break
		}
	}
	err = preserveDownloadGroup(f, groupOnlyInfo{FileInfo: info, gid: foreign})
	if !errors.Is(err, syscall.EPERM) {
		t.Fatalf("preserveDownloadGroup to group %d = %v, want EPERM", foreign, err)
	}
	// The same group is not an error and changes nothing.
	if err := preserveDownloadGroup(f, info); err != nil {
		t.Fatalf("preserveDownloadGroup to the current group: %v", err)
	}
}
