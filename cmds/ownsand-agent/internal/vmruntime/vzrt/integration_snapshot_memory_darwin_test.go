// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt_test

import (
	"errors"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func snapshotRestorePath(snapshot *ownsandv1.SnapshotStateEntry, memoryUnavailable string) (ownsandv1.SandboxRestorePath, error) {
	if memoryUnavailable != "" {
		return ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT, nil
	}
	if !snapshot.GetHasMemoryState() {
		return ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_UNSPECIFIED, errors.New("fixture expected a memory-state snapshot for the NONE guest, but capture returned a disk-only snapshot")
	}
	return ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE, nil
}

func (e *env) checkSnapshotMemoryRestore(snapshotID string, guestOS ownsandv1.GuestOs, memoryUnavailable string) {
	e.t.Helper()
	e.t.Run("cancel-during-restored-readiness", func(t *testing.T) {
		if memoryUnavailable != "" {
			t.Skip(memoryUnavailable)
		}
		e.requireCanceledRestore(t, snapshotID, guestOS)
	})
	e.t.Run("restored-clock", func(t *testing.T) {
		if memoryUnavailable != "" {
			t.Skip(memoryUnavailable)
		}
		e.checkRestoreClock(t, snapshotID, guestOS)
	})
}

func TestSnapshotRestorePath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name              string
		memoryUnavailable string
		hasMemoryState    bool
		wantPath          ownsandv1.SandboxRestorePath
		wantError         string
	}{
		{
			name:      "supported disk-only response",
			wantError: "fixture expected a memory-state snapshot",
		},
		{
			name:           "supported memory response",
			hasMemoryState: true,
			wantPath:       ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE,
		},
		{
			name:              "unsupported disk-only response",
			memoryUnavailable: "macOS 14 save and restore APIs are unavailable",
			wantPath:          ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_DISK_COLD_BOOT,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, err := snapshotRestorePath(&ownsandv1.SnapshotStateEntry{HasMemoryState: tc.hasMemoryState}, tc.memoryUnavailable)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("snapshot check = %v, %v; want error containing %q", path, err, tc.wantError)
				}
				return
			}
			if err != nil || path != tc.wantPath {
				t.Fatalf("snapshot check = %v, %v; want %v", path, err, tc.wantPath)
			}
		})
	}
}
