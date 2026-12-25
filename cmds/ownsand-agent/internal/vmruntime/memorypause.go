// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"context"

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
	// stateDir finishes the pause or reports a definite result.
	PauseToMemoryState(ctx context.Context, vm VM, stateDir string) (SavedStateInfo, error)

	// RestoreFromMemoryState creates a new VM from the saved state in stateDir
	// (same disk, resources, network mode), restores the memory state, resumes
	// vCPUs, connects to the guest helper, sets the guest clock and deletes
	// stateDir on success. A failure before the guest could run keeps the state
	// complete. On restore failure it stops any created VM, keeps the files of
	// the sandbox for Delete and returns an error (it MUST NEVER cold-boot the
	// disk in place of a restore).
	RestoreFromMemoryState(ctx context.Context, spec Spec, stateDir string) (VM, error)

	// HasCompleteSavedState reports whether stateDir contains a complete saved
	// memory state that this runtime can restore, and its total size in bytes.
	HasCompleteSavedState(stateDir string) (int64, bool)

	// SnapshotFromSavedState captures a snapshot into dstDir from a paused
	// sandbox whose VM is stopped with saved state in stateDir.
	SnapshotFromSavedState(ctx context.Context, spec Spec, stateDir, dstDir string) (SnapshotInfo, error)
}
