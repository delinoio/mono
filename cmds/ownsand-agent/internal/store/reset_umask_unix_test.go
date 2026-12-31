// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

const wipeUmaskTestDir = "OWNSAND_WIPE_UMASK_TEST_DIR"

// TestWipeLocalDataRestrictiveUmask checks that the recreated state
// subdirectories keep the owner-only mode when the process umask removes the
// owner access bits from a newly created directory.
func TestWipeLocalDataRestrictiveUmask(t *testing.T) {
	if dir := os.Getenv(wipeUmaskTestDir); dir != "" {
		// Change the process-wide umask only in this dedicated subprocess.
		defer unix.Umask(unix.Umask(0o600))
		checkWipeLocalDataUnderUmask(t, filepath.Join(dir, "state"))
		return
	}
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission checks, so the modes cannot expose the defect")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWipeLocalDataRestrictiveUmask$")
	cmd.Env = append(os.Environ(), wipeUmaskTestDir+"="+t.TempDir())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restrictive umask subprocess: %v\n%s", err, output)
	}
}

func checkWipeLocalDataUnderUmask(t *testing.T, root string) {
	t.Helper()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	const sandboxID = "00000000-0000-7000-8000-000000000001"
	if err := s.SaveSandbox(sandboxID, map[string]bool{"saved": true}); err != nil {
		t.Fatal(err)
	}
	lock, err := s.LockCleanup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lock.WipeLocalData(); err != nil {
		t.Fatal(err)
	}
	for _, name := range stateSubdirs {
		requireStatePathMode(t, s.Path(name), 0o700)
		entries, err := os.ReadDir(s.Path(name))
		if err != nil || len(entries) != 0 {
			t.Fatalf("%s entries = %v, %v, want empty", name, entries, err)
		}
	}
	// The same store reads the emptied inventories without a reopen.
	loaded := 0
	if err := s.LoadSandboxes(func([]byte) error { loaded++; return nil }); err != nil || loaded != 0 {
		t.Fatalf("LoadSandboxes = %d records, %v, want none", loaded, err)
	}
	cleanups, err := s.LoadSandboxCleanups()
	if err != nil || len(cleanups) != 0 {
		t.Fatalf("LoadSandboxCleanups = %v, %v, want none", cleanups, err)
	}
	err = s.LoadSnapshots(func([]byte) error { loaded++; return nil }, func(string) { loaded++ }, func(string, error) { loaded++ })
	if err != nil || loaded != 0 {
		t.Fatalf("LoadSnapshots = %d entries, %v, want none", loaded, err)
	}
}
