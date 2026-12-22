// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// checkUndersizedDiskRejection returns nil only when a create failed as the
// typed FAILED_PRECONDITION command error with the disk-size reason and left a
// FAILED record with the CREATE_FAILED end reason. The sandbox manager reports
// the same code for any unsupported-runtime failure, so the code alone does
// not identify the disk-size rejection: the message must be the disk-size
// message for requestedGiB. requiredGiB is the minimum the message must name;
// 0 means the minimum is not known and any whole-GiB minimum is accepted.
func checkUndersizedDiskRejection(entry *ownsandv1.SandboxStateEntry, err error, requestedGiB, requiredGiB int64) error {
	var commandErr *sandboxes.CommandError
	if !errors.As(err, &commandErr) {
		return fmt.Errorf("create error %v is not a command error", err)
	}
	if commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		return fmt.Errorf("create failed with %v, want %v: %w", commandErr.Code, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, err)
	}
	if !diskSizeMessage(requestedGiB, requiredGiB).MatchString(commandErr.Message) {
		return fmt.Errorf("create failed with message %q, want the disk-size rejection for a requested %d GiB (minimum %d GiB, 0 means unknown): %w",
			commandErr.Message, requestedGiB, requiredGiB, err)
	}
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		return fmt.Errorf("record state %v and end reason %v, want %v and %v",
			entry.GetState(), entry.GetEndReason(),
			ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED)
	}
	return nil
}

// diskSizeMessage matches the whole message that the sandbox manager reports
// for a *vmruntime.DiskSizeError ("the sandbox disk needs at least %d GiB, not
// the requested %d GiB"). A zero requiredGiB matches any whole-GiB minimum.
func diskSizeMessage(requestedGiB, requiredGiB int64) *regexp.Regexp {
	required := `\d+`
	if requiredGiB > 0 {
		required = fmt.Sprintf("%d", requiredGiB)
	}
	return regexp.MustCompile(fmt.Sprintf(`^the sandbox disk needs at least %s GiB, not the requested %d GiB$`, required, requestedGiB))
}

// checkVMDirAbsent returns nil only when the lstat of the VM directory of
// sandboxID proves that no entry exists at that path. It uses lstat and not
// stat, because stat follows a symlink: a dangling symlink at the path would
// report "does not exist" and so pass as removed although the entry is still
// there. Any other lstat error, such as a permission error, is not proof of
// removal.
func checkVMDirAbsent(vmsDir, sandboxID string) error {
	return checkVMDirAbsentWith(os.Lstat, vmsDir, sandboxID)
}

// checkVMDirAbsentWith is checkVMDirAbsent with an injectable lstat function,
// so a test can produce an lstat error that is not "does not exist" on every
// OS (a path below a regular file is "not found" on Windows).
func checkVMDirAbsentWith(lstat func(string) (os.FileInfo, error), vmsDir, sandboxID string) error {
	_, err := lstat(filepath.Join(vmsDir, sandboxID))
	switch {
	case err == nil:
		return fmt.Errorf("the VM directory of sandbox %s exists", sandboxID)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return fmt.Errorf("cannot prove that the VM directory of sandbox %s is gone: %w", sandboxID, err)
	}
}

// cleanupReporter is the part of testing.TB that closeRuntimeAtCleanup uses,
// so that a test can observe what the cleanup reports.
type cleanupReporter interface {
	Helper()
	Cleanup(func())
	Errorf(format string, args ...any)
}

// closeRuntimeAtCleanup closes a fixture runtime when the test ends and fails
// the test when the close fails. Close stops and removes every VM that the
// test left, so its error can be the only report of a VM or a directory that
// stays on the host. An error from a cleanup is also reported after a Fatal.
func closeRuntimeAtCleanup(t cleanupReporter, rt io.Closer) {
	t.Helper()
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("close the runtime: %v", err)
		}
	})
}

// checkOutboundWindowsCreate asks rt to create an OUTBOUND Windows sandbox and
// returns nil only when the runtime rejects the network mode and leaves no VM
// directory. It asks the runtime and not the sandbox manager, because the
// manager reports the same FAILED_PRECONDITION message for every
// unsupported-runtime failure.
func checkOutboundWindowsCreate(ctx context.Context, rt vmruntime.Runtime, vmsDir string, resources *ownsandv1.Resources) error {
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	vm, err := rt.Create(ctx, vmruntime.Spec{
		SandboxID:   id,
		GuestOS:     ownsandv1.GuestOs_GUEST_OS_WINDOWS,
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		Resources:   resources,
		Dir:         filepath.Join(vmsDir, id),
	})
	if err := checkOutboundWindowsRejection(vm, err); err != nil {
		return err
	}
	return checkVMDirAbsent(vmsDir, id)
}

// checkOutboundWindowsRejection returns nil only when a create returned no VM
// and the network-mode rejection of the Hyper-V runtime. The runtime returns
// that error before it loads the Host Compute Service. Other failures also wrap
// ErrUnsupported (the host architecture, the disk size or a missing Host
// Compute Service), so the whole message must match.
func checkOutboundWindowsRejection(vm vmruntime.VM, err error) error {
	if vm != nil {
		return fmt.Errorf("create returned a VM for an OUTBOUND Windows sandbox (error %v)", err)
	}
	want := vmruntime.ErrUnsupported.Error() + ": Windows sandboxes run only with network mode NONE in this version"
	if !errors.Is(err, vmruntime.ErrUnsupported) || err.Error() != want {
		return fmt.Errorf("create error %v, want the network-mode rejection %q", err, want)
	}
	return nil
}
