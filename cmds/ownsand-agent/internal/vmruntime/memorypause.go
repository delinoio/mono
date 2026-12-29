// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"context"
	"fmt"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// CheckMemoryStatePause is the ID of the hypervisor check that a runtime
// reports when it offers the memory-state pause. The sandbox manager uses the
// memory-state pause only while the check passes: a runtime can implement
// MemoryStatePauser and still have the pause switched off, because its save and
// restore are not verified.
const CheckMemoryStatePause = "memory-state-pause"

// OffersMemoryStatePause reports whether checks holds a passing
// CheckMemoryStatePause.
func OffersMemoryStatePause(checks []*ownsandv1.HypervisorCheck) bool {
	for _, c := range checks {
		if c.GetCheckId() == CheckMemoryStatePause {
			return c.GetPassed()
		}
	}
	return false
}

// ErrSaveUnfinished reports a memory-state pause whose state is staged on disk
// while the stop of the VM or the completion of the state failed. The VM can have
// ended already. The state stays, and a repeated PauseToMemoryState with the same
// directory finishes it. It wraps ErrStateUncertain.
var ErrSaveUnfinished = fmt.Errorf("the pause to the saved memory state is unfinished: %w", ErrStateUncertain)

// SavedStateInfo describes a sandbox memory state saved to disk by a runtime.
type SavedStateInfo struct {
	Dir       string
	SizeBytes int64
}

// MemoryStatePauser is an optional interface implemented by runtimes that save
// VM memory and virtual device state to disk on pause, stop the VM so it holds
// no vCPU or memory, and restore the saved state into a new VM on resume
// (including after an agent restart or host reboot).
type MemoryStatePauser interface {
	// PauseToMemoryState flushes the guest, pauses vCPUs, saves VM memory and
	// virtual device state into stateDir, and stops the VM. A success closes
	// the Exited channel of vm. On save failure it attempts to resume the VM
	// and returns an error so the sandbox stays RUNNING. ctx ends the pause
	// only before the save starts. An error that wraps ErrStateUncertain
	// leaves the VM in an unknown state, and a repeated call with the same
	// stateDir finishes the pause or reports a definite result. The error wraps
	// ErrSaveUnfinished when only the last steps after the save are missing, also
	// when the VM already ended.
	PauseToMemoryState(ctx context.Context, vm VM, stateDir string) (SavedStateInfo, error)

	// RestoreFromMemoryState creates a new VM from the saved state in stateDir
	// (same disk, resources, network mode), restores the memory state, resumes
	// vCPUs, connects to the guest helper, sets the guest clock and deletes
	// stateDir on success. A failure before the guest could run keeps the state
	// complete. On restore failure it stops any created VM, keeps the files of
	// the sandbox for Delete and returns an error (it MUST NEVER cold-boot the
	// disk in place of a restore). A saved state access failure can wrap
	// ErrUnreadableSavedState only before the guest can modify its disk and
	// after any VM created by the restore has stopped, so the caller can retry.
	RestoreFromMemoryState(ctx context.Context, spec Spec, stateDir string) (VM, error)

	// CheckSavedState returns the size of the complete saved state in stateDir.
	// It distinguishes missing or damaged state (ErrIncompleteSavedState) from
	// failed file access (ErrUnreadableSavedState).
	CheckSavedState(stateDir string) (int64, error)

	// SnapshotFromSavedState captures a snapshot into dstDir from a paused
	// sandbox whose VM is stopped with saved state in stateDir.
	SnapshotFromSavedState(ctx context.Context, spec Spec, stateDir, dstDir string) (SnapshotInfo, error)
}
