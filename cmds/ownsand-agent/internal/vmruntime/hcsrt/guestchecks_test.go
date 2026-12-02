// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// checkUndersizedDiskRejection returns nil only when a create failed as the
// typed FAILED_PRECONDITION command error and left a FAILED record with the
// CREATE_FAILED end reason. A different create failure (for example an
// INTERNAL one) is not the rejection of an undersized disk.
func checkUndersizedDiskRejection(entry *ownsandv1.SandboxStateEntry, err error) error {
	var commandErr *sandboxes.CommandError
	if !errors.As(err, &commandErr) {
		return fmt.Errorf("create error %v is not a command error", err)
	}
	if commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		return fmt.Errorf("create failed with %v, want %v: %w", commandErr.Code, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, err)
	}
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		return fmt.Errorf("record state %v and end reason %v, want %v and %v",
			entry.GetState(), entry.GetEndReason(),
			ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED)
	}
	return nil
}

// checkVMDirAbsent returns nil only when the stat of the VM directory of
// sandboxID proves that it does not exist. Any other stat error, such as a
// permission error, is not proof of removal.
func checkVMDirAbsent(vmsDir, sandboxID string) error {
	return checkVMDirAbsentWith(os.Stat, vmsDir, sandboxID)
}

// checkVMDirAbsentWith is checkVMDirAbsent with an injectable stat function,
// so a test can produce a stat error that is not "does not exist" on every
// OS (a path below a regular file is "not found" on Windows).
func checkVMDirAbsentWith(stat func(string) (os.FileInfo, error), vmsDir, sandboxID string) error {
	_, err := stat(filepath.Join(vmsDir, sandboxID))
	switch {
	case err == nil:
		return fmt.Errorf("the VM directory of sandbox %s exists", sandboxID)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return fmt.Errorf("cannot prove that the VM directory of sandbox %s is gone: %w", sandboxID, err)
	}
}
