// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// otherGroup returns a group of the test account that differs from the group
// that the state workspace files get, or skips the test when there is none.
func otherGroup(t *testing.T) int {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, gid := range groups {
		if gid != os.Getegid() {
			return gid
		}
	}
	t.Skip("the test account has no group besides its effective group")
	return 0
}

func fileGroup(t *testing.T, path string) int {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("%s has no group information", path)
	}
	return int(stat.Gid)
}

// uploadNewFile writes three bytes to a new file named name in dir through the
// helper and finishes with mode 0640.
func uploadNewFile(t *testing.T, h *harness, dir, name string) string {
	t.Helper()
	target := filepath.Join(dir, name)
	id := newID(t)
	salt := make([]byte, 32)
	first := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: salt, Data: []byte("abc")}
	if _, errd := h.write(first); errd != nil {
		t.Fatalf("first chunk: %v", errd)
	}
	fin := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: salt,
		Finish: &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o640},
	}
	if resp, errd := h.write(fin); errd != nil || !resp.GetFinished() {
		t.Fatalf("finish: %v %v", resp, errd)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "abc" {
		t.Fatalf("target = %q, %v", got, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("target mode = %v, %v", info, err)
	}
	return target
}

// TestWriteNewFileGroupMatchesOrdinaryCreation checks that a new file takes the
// group that an ordinary file creation in the destination directory gives,
// while the private state workspace has another group.
func TestWriteNewFileGroupMatchesOrdinaryCreation(t *testing.T) {
	t.Parallel()
	group := otherGroup(t)
	for _, tc := range []struct {
		name   string
		setgid bool
	}{
		{name: "setgid parent", setgid: true},
		{name: "plain parent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, nil)
			dir := filepath.Join(t.TempDir(), "target")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chown(dir, -1, group); err != nil {
				t.Fatal(err)
			}
			if tc.setgid {
				if err := os.Chmod(dir, 0o755|os.ModeSetgid); err != nil {
					t.Fatal(err)
				}
			}
			// An ordinary creation in the same directory decides the expectation.
			control := filepath.Join(dir, "control")
			if err := os.WriteFile(control, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			want := fileGroup(t, control)
			if tc.setgid && want != group {
				t.Skipf("this filesystem does not inherit the group of a setgid directory (got %d)", want)
			}
			target := uploadNewFile(t, h, dir, "out.bin")
			if got := fileGroup(t, target); got != want {
				t.Fatalf("uploaded file group = %d, want the ordinary creation group %d", got, want)
			}
		})
	}
}

// TestWriteNewFileGroupKeepsWorkspaceGroupWhenSame covers a destination whose
// ordinary creation group is already the group of the state workspace: the
// helper must not change the group.
func TestWriteNewFileGroupKeepsWorkspaceGroupWhenSame(t *testing.T) { //nolint:paralleltest // Replaces writeSeedChown to count group changes.
	original := writeSeedChown
	defer func() { writeSeedChown = original }()
	calls := 0
	writeSeedChown = func(seed *os.File, gid int) error {
		calls++
		return original(seed, gid)
	}
	h := newHarness(t, nil)
	dir := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(dir, "control")
	if err := os.WriteFile(control, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want := fileGroup(t, control)
	if want != fileGroup(t, filepath.Dir(h.srv.writes.reservationDir)) {
		t.Skip("the destination and the state workspace differ in group")
	}
	target := uploadNewFile(t, h, dir, "out.bin")
	if got := fileGroup(t, target); got != want {
		t.Fatalf("uploaded file group = %d, want %d", got, want)
	}
	if calls != 0 {
		t.Fatalf("group changed %d times, want none", calls)
	}
}

// TestWriteNewFileGroupChangeFailure covers a group change that the system
// refuses. An account that may not use the group (EPERM) keeps the workspace
// group and the upload succeeds. Any other failure fails the write and leaves
// no staging file or reservation behind.
func TestWriteNewFileGroupChangeFailure(t *testing.T) { //nolint:paralleltest // Replaces writeSeedChown to model a refused group change.
	original := writeSeedChown
	defer func() { writeSeedChown = original }()
	h := newHarness(t, nil)
	dir := filepath.Join(t.TempDir(), "target")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Force a group change by pretending that the destination has another group.
	group := fileGroup(t, filepath.Dir(h.srv.writes.reservationDir)) + 1
	originalGroup := writeDestinationGroup
	defer func() { writeDestinationGroup = originalGroup }()
	writeDestinationGroup = func(string) (int, error) { return group, nil }

	writeSeedChown = func(*os.File, int) error { return syscall.EPERM }
	target := uploadNewFile(t, h, dir, "kept.bin")
	if got, want := fileGroup(t, target), fileGroup(t, filepath.Dir(h.srv.writes.reservationDir)); got != want {
		t.Fatalf("group after refused change = %d, want the workspace group %d", got, want)
	}

	writeSeedChown = func(*os.File, int) error { return syscall.EIO }
	id := newID(t)
	req := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: id, Path: filepath.Join(dir, "failed.bin"), BindingSalt: make([]byte, 32), Data: []byte("abc"),
	}
	if _, errd := h.write(req); errd == nil {
		t.Fatal("write succeeded although the group change failed")
	}
	if _, err := os.Lstat(tempPath(req.GetPath(), id)); !os.IsNotExist(err) {
		t.Fatalf("staging file left: %v", err)
	}
	entries, err := os.ReadDir(h.srv.writes.reservationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if len(entry.Name()) >= len(reservationPrefix) && entry.Name()[:len(reservationPrefix)] == reservationPrefix {
			t.Fatalf("reservation left: %s", entry.Name())
		}
	}
}
