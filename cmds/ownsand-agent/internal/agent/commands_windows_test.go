// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package agent

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/snapxfer"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestSnapshotImportMapsWin32DiskExhaustion checks that a Windows disk-full or
// quota error ends a snapshot import with RESOURCE_EXHAUSTED and a message
// without a state path, during the transfer and during the READY staging or
// publication, and that another filesystem error keeps its status.
func TestSnapshotImportMapsWin32DiskExhaustion(t *testing.T) {
	t.Parallel()
	const message = "snapshot import ran out of local disk space"
	const path = `C:\ProgramData\ownsand-agent\snapshots\id\.record.staged`
	for _, tc := range []struct {
		name      string
		cause     syscall.Errno
		exhausted bool
	}{
		{"disk full", windows.ERROR_DISK_FULL, true},
		{"handle disk full", windows.ERROR_HANDLE_DISK_FULL, true},
		{"disk quota exceeded", windows.ERROR_DISK_QUOTA_EXCEEDED, true},
		{"access denied", windows.ERROR_ACCESS_DENIED, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transfer := snapshotImportFailure(fmt.Errorf("snapxfer: download part 1: %w",
				&snapxfer.LocalError{Err: &os.PathError{Op: "write", Path: path, Err: tc.cause}}))
			want := ownsandv1.ErrorCode_ERROR_CODE_INTERNAL
			if tc.exhausted {
				want = ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED
			}
			if transfer.Code != want || (tc.exhausted && transfer.Message != message) {
				t.Errorf("transfer failure = %v, want %v", transfer, want)
			}
			for stage, err := range map[string]error{
				"staging":     fmt.Errorf("sandboxes: stage imported snapshot: %w", &fs.PathError{Op: "write", Path: path, Err: tc.cause}),
				"publication": fmt.Errorf("sandboxes: publish imported snapshot: %w", &os.LinkError{Op: "rename", Old: path, New: path, Err: tc.cause}),
			} {
				got := snapshotPublishFailure(err)
				if !tc.exhausted {
					if got != nil {
						t.Errorf("%s failure = %v, want the error to keep its own status", stage, got)
					}
					continue
				}
				if got == nil || got.Code != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED || got.Message != message {
					t.Errorf("%s failure = %v, want RESOURCE_EXHAUSTED without a path", stage, got)
				}
			}
		})
	}
}
