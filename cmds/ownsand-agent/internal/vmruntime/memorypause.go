// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import "context"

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
	// virtual device state into stateDir, and stops the VM. On save failure it
	// attempts to resume the VM and returns an error so the sandbox stays RUNNING.
	PauseToMemoryState(ctx context.Context, vm VM, stateDir string) (SavedStateInfo, error)

	// RestoreFromMemoryState creates a new VM from the saved state in stateDir
	// (same disk, resources, network mode), restores the memory state, resumes
	// vCPUs, connects to the guest helper, and deletes stateDir on success.
	// On restore failure it cleans up any created VM and returns an error (it
	// MUST NEVER cold-boot the disk in place of a restore).
	RestoreFromMemoryState(ctx context.Context, spec Spec, stateDir string) (VM, error)

	// HasCompleteSavedState reports whether stateDir contains a complete saved
	// memory state that this runtime can restore, and its total size in bytes.
	HasCompleteSavedState(stateDir string) (int64, bool)

	// SnapshotFromSavedState captures a snapshot into dstDir from a paused
	// sandbox whose VM is stopped with saved state in stateDir.
	SnapshotFromSavedState(ctx context.Context, spec Spec, stateDir, dstDir string) (SnapshotInfo, error)
}
