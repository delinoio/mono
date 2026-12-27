// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"golang.org/x/sys/unix"
)

// A concurrent account that can write the destination directory replaces the
// new workspace between its creation and the mode repair. The helper must not
// change the mode of what it finds there, must not accept it as the workspace
// and must leave it in place.
func TestMkdirWriteReservationLeavesReplacedEntryUnchanged(t *testing.T) { //nolint:paralleltest // Replaces afterWriteWorkspaceMkdir.
	type replacement struct {
		name     string
		mode     os.FileMode // Mode of the object that the helper must not change.
		replace  func(t *testing.T, path, victim string)
		isTarget bool // The replacement entry is the victim itself.
	}
	cases := []replacement{
		{
			name: "symlink to a directory",
			mode: 0o755,
			replace: func(t *testing.T, path, victim string) {
				if err := os.Symlink(victim, path); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "directory with group and other access",
			mode: 0o755,
			replace: func(t *testing.T, path, victim string) {
				if err := os.Rename(victim, path); err != nil {
					t.Fatal(err)
				}
			},
			isTarget: true,
		},
		{
			name: "regular file",
			mode: 0o644,
			replace: func(t *testing.T, path, victim string) {
				if err := os.Remove(victim); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("unrelated"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			isTarget: true,
		},
		{
			name: "symlink to a regular file",
			mode: 0o644,
			replace: func(t *testing.T, path, victim string) {
				if err := os.Remove(victim); err != nil {
					t.Fatal(err)
				}
				file := victim + "-file"
				if err := os.WriteFile(file, []byte("unrelated"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(file, 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(file, path); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	original := afterWriteWorkspaceMkdir
	defer func() { afterWriteWorkspaceMkdir = original }()
	for _, tc := range cases {
		for _, viaOpen := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s open=%t", tc.name, viaOpen), func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, "workspace")
				victim := filepath.Join(dir, "victim")
				if err := os.Mkdir(victim, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(victim, 0o755); err != nil {
					t.Fatal(err)
				}
				afterWriteWorkspaceMkdir = func(got string) {
					if got != path {
						t.Errorf("hook path = %q, want %q", got, path)
					}
					if err := os.Remove(got); err != nil {
						t.Fatal(err)
					}
					tc.replace(t, got, victim)
				}
				var err error
				if viaOpen {
					var root *os.Root
					root, _, err = openWriteWorkspace(path, true)
					if root != nil {
						root.Close()
						t.Fatal("the helper accepted a replaced workspace")
					}
				} else {
					err = mkdirWriteReservation(path)
				}
				if !errors.Is(err, errWriteWorkspaceRejected) {
					t.Fatalf("error = %v, want the workspace rejection", err)
				}
				// The replacement stays and keeps its mode.
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatalf("the helper removed the replacement: %v", err)
				}
				if tc.isTarget && info.Mode().Perm() != tc.mode {
					t.Fatalf("replacement mode = %04o, want %04o", info.Mode().Perm(), tc.mode)
				}
				if tc.isTarget {
					return
				}
				// A link points at an unrelated object: its mode is unchanged.
				target, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				want := tc.mode
				if target.IsDir() {
					want = 0o755
				}
				if target.Mode().Perm() != want {
					t.Fatalf("linked object mode = %04o, want %04o", target.Mode().Perm(), want)
				}
			})
		}
	}
}

// TestWriteWorkspaceCreationUnderRestrictiveUmask initializes the write
// workspace in the destination directory, as a write to another volume does,
// while the process umask removes owner access from everything that the helper
// creates. It runs once per umask in a subprocess, which isolates the
// process-wide umask from the other tests. The standard umask is the control.
func TestWriteWorkspaceCreationUnderRestrictiveUmask(t *testing.T) {
	t.Parallel()
	const (
		childEnv    = "OWNSAND_WORKSPACE_UMASK_TEST_DIR"
		childUmask  = "OWNSAND_WORKSPACE_UMASK_TEST_UMASK"
		childMarker = "OWNSAND_WORKSPACE_UMASK_TEST_CHILD"
	)
	if os.Getenv(childMarker) != "1" {
		for _, mask := range []int{0o022, 0o200, 0o400, 0o277, 0o600} {
			t.Run(fmt.Sprintf("umask %04o", mask), func(t *testing.T) {
				t.Parallel()
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWriteWorkspaceCreationUnderRestrictiveUmask$", "-test.v")
				cmd.Env = append(os.Environ(), childEnv+"="+t.TempDir(), childUmask+"="+strconv.FormatInt(int64(mask), 8), childMarker+"=1")
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("umask subprocess: %v\n%s", err, output)
				}
				t.Logf("%s", output)
			})
		}
		return
	}

	mask, err := strconv.ParseInt(os.Getenv(childUmask), 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, nil)
	dir := filepath.Join(os.Getenv(childEnv), "target")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Report the primary workspace as another volume, so that the write falls
	// back to a workspace in the destination directory.
	primary := h.srv.writes.reservationDir
	original := stageLink
	defer func() { stageLink = original }()
	stageLink = func(seed string, pinned *os.File, staging string) error {
		if filepath.Dir(filepath.Dir(seed)) == primary {
			return writeVolumeMismatch
		}
		return original(seed, pinned, staging)
	}
	defer unix.Umask(unix.Umask(int(mask)))

	target := filepath.Join(dir, "out.bin")
	id := newID(t)
	salt := make([]byte, 32)
	first := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: salt, Data: []byte("abc")}
	if _, errd := h.write(first); errd != nil {
		t.Fatalf("first chunk under umask %04o: %v", mask, errd)
	}
	workspace := filepath.Join(dir, h.srv.writes.reservationName)
	info, err := os.Stat(workspace)
	if err != nil {
		t.Fatalf("workspace in the destination directory: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("workspace mode = %04o, want 0700", got)
	}
	fin := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: salt,
		Finish: &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o640},
	}
	if resp, errd := h.write(fin); errd != nil || !resp.GetFinished() {
		t.Fatalf("finish under umask %04o: %v %v", mask, resp, errd)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "abc" {
		t.Fatalf("target = %q, %v", got, err)
	}
	info, err = os.Stat(workspace)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("reusable workspace after publication: %v %v", info, err)
	}
}

// A destination directory that this account can write and search but not read
// (mode 0300) must still accept the workspace: the helper pins the directory
// without reading it, as the staging and publication paths do.
func TestMkdirWriteReservationInUnreadableDestination(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory, so the case cannot be reproduced")
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, "dest")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dest, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dest, 0o700) })
	if _, err := os.ReadDir(dest); err == nil {
		t.Skip("the file system still lets this account read a mode 0300 directory")
	}
	workspace := filepath.Join(dest, "workspace")
	if err := mkdirWriteReservation(workspace); err != nil {
		t.Fatalf("workspace in an unreadable destination: %v", err)
	}
	st, err := os.Lstat(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Fatalf("workspace = %v, want a directory with mode 0700", st.Mode())
	}
}

// A helper that stopped before the mode repair, or an older helper without one,
// leaves a private workspace without owner access. A later upload must restore
// that access, both in the state directory and in the destination directory of
// a write to another volume.
func TestWriteRestoresOwnerAccessOfExistingWorkspace(t *testing.T) { //nolint:paralleltest // Replaces stageLink.
	for _, inDestination := range []bool{false, true} {
		for _, mode := range []os.FileMode{0o500, 0o300, 0o400, 0o600, 0o000} {
			t.Run(fmt.Sprintf("destination=%t mode %04o", inDestination, mode), func(t *testing.T) {
				h := newHarness(t, nil)
				dir := t.TempDir()
				primary := h.srv.writes.reservationDir
				workspace := primary
				if inDestination {
					workspace = filepath.Join(dir, h.srv.writes.reservationName)
					original := stageLink
					t.Cleanup(func() { stageLink = original })
					stageLink = func(seed string, pinned *os.File, staging string) error {
						if filepath.Dir(filepath.Dir(seed)) == primary {
							return writeVolumeMismatch
						}
						return original(seed, pinned, staging)
					}
				}
				if err := os.Mkdir(workspace, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(workspace, mode); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(workspace, 0o700) })

				target := filepath.Join(dir, "out.bin")
				id := newID(t)
				salt := make([]byte, 32)
				first := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: salt, Data: []byte("abc")}
				if _, errd := h.write(first); errd != nil {
					t.Fatalf("first chunk: %v", errd)
				}
				info, err := os.Lstat(workspace)
				if err != nil || info.Mode().Perm() != 0o700 {
					t.Fatalf("restored workspace = %v, %v, want mode 0700", info, err)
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
			})
		}
	}
}

// Only a private directory of the helper's account gets its owner access back.
// Every other entry at the workspace path is rejected and keeps its mode.
func TestOpenWriteWorkspaceLeavesIneligibleEntriesUnchanged(t *testing.T) {
	t.Parallel()
	mkdir := func(t *testing.T, path string, mode os.FileMode) {
		t.Helper()
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
	}
	// Each case returns the object whose mode must not change.
	cases := map[string]struct {
		mode    os.FileMode
		prepare func(t *testing.T, path string, mode os.FileMode) string
	}{
		"group access": {0o550, func(t *testing.T, path string, mode os.FileMode) string {
			mkdir(t, path, mode)
			return path
		}},
		"other access": {0o505, func(t *testing.T, path string, mode os.FileMode) string {
			mkdir(t, path, mode)
			return path
		}},
		"symlink to a private directory": {0o500, func(t *testing.T, path string, mode os.FileMode) string {
			victim := path + "-victim"
			mkdir(t, victim, mode)
			if err := os.Symlink(victim, path); err != nil {
				t.Fatal(err)
			}
			return victim
		}},
		"regular file": {0o400, func(t *testing.T, path string, mode os.FileMode) string {
			if err := os.WriteFile(path, []byte("unrelated"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			return path
		}},
		"directory of another account": {0o500, func(t *testing.T, path string, mode os.FileMode) string {
			if os.Geteuid() != 0 {
				t.Skip("only root can give a directory to another account")
			}
			mkdir(t, path, mode)
			if err := os.Chown(path, 65534, 65534); err != nil {
				t.Fatal(err)
			}
			return path
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "workspace")
			kept := tc.prepare(t, path, tc.mode)
			root, _, err := openWriteWorkspace(path, true)
			if root != nil {
				root.Close()
			}
			if !errors.Is(err, errWriteWorkspaceRejected) {
				t.Fatalf("error = %v, want the workspace rejection", err)
			}
			info, err := os.Lstat(kept)
			if err != nil || info.Mode().Perm() != tc.mode {
				t.Fatalf("entry = %v, %v, want mode %04o", info, err, tc.mode)
			}
		})
	}
}
