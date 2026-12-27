// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// contentDir is the directory inside a snapshot directory that holds what
// the runtime wrote.
const contentDir = "content"

// SnapshotRecord is the persisted record of a local snapshot.
type SnapshotRecord struct {
	SnapshotID         string                  `json:"snapshot_id"`
	SourceSandboxID    string                  `json:"source_sandbox_id,omitempty"`
	State              ownsandv1.SnapshotState `json:"state"`
	GuestOS            ownsandv1.GuestOs       `json:"guest_os"`
	VCPUCount          int32                   `json:"vcpu_count"`
	MemoryMiB          int64                   `json:"memory_mib"`
	DiskGiB            int64                   `json:"disk_gib"`
	NetworkMode        ownsandv1.NetworkMode   `json:"network_mode"`
	HasMemoryState     bool                    `json:"has_memory_state"`
	SizeBytes          int64                   `json:"size_bytes"`
	MacOSHardwareModel []byte                  `json:"macos_hardware_model,omitempty"`
}

type snapshot struct {
	rec SnapshotRecord
	// dir is the content directory.
	dir string
	// users counts the creates and exports that read the content now; a
	// delete waits until it is zero.
	users int
	// deleting is set when a delete arrives or a removal starts. The snapshot
	// takes no new users, and the last user deletes it. The entry leaves
	// Manager.snapshots only after removal succeeds. A failed removal stays
	// visible in the state report and a repeated delete can retry it.
	deleting bool
	// unpublished marks the cleanup entry of a create whose capture failed
	// before it published a record. It holds no content that a reader can
	// use, and a create that a delete canceled returns ABORTED instead of
	// the entry's conflict error. It is set when the entry is made and
	// never changes.
	unpublished bool
	// removeMu serializes the removals of this snapshot: an explicit delete,
	// the release of the last reader and the removal that an import runs
	// before it replaces the copy. It is taken before Manager.mu, never while
	// Manager.mu is held.
	removeMu sync.Mutex
}

// pendingSnapshot marks a snapshot that a create command was received for
// and that is not published yet. It is kept in Manager.pending, not in
// Manager.snapshots, so that the snapshot is not usable and not reported
// before it is complete. It exists from the receipt of the first create
// command until the last create command of the ID ended, so a delete that
// arrives while a create waits for its sandbox lock, or before the create
// starts to run, still finds it.
type pendingSnapshot struct {
	// claims holds the create commands received and not ended, guarded by
	// Manager.mu.
	claims map[*SnapshotCreateClaim]struct{}
	// capturing is set, under Manager.mu, while the runtime captures the
	// content. A second create then fails its precondition.
	capturing bool
}

// SnapshotCreateClaim registers one received create_snapshot command before
// it runs. The command goroutines run concurrently, so a delete_snapshot
// command that the control plane sends right after a create can run before
// the create reaches Manager.CreateSnapshot, and the create can wait for the
// sandbox lock for a long time. The claim is taken in the receive order of
// the commands, so the delete finds it and cancels the create: the create
// then returns ABORTED without publishing a ready record. A failed cleanup
// stays available to a repeated delete. A delete cancels the claims that
// exist when the agent receives it.
type SnapshotCreateClaim struct {
	m  *Manager
	id string
	// deleted is set, under Manager.mu, when a delete arrived after the
	// claim was taken.
	deleted bool
	// registered is false for the claim of an invalid snapshot ID, which the
	// create rejects before it uses the claim.
	registered bool
}

// ClaimSnapshotCreate registers the receipt of a create_snapshot command for
// the snapshot ID. The caller passes the claim to CreateClaimedSnapshot and
// releases it after the command ended. It is safe to call from the receive
// loop: it only takes Manager.mu and never blocks on a sandbox.
func (m *Manager) ClaimSnapshotCreate(snapshotID string) *SnapshotCreateClaim {
	claim := &SnapshotCreateClaim{m: m, id: snapshotID}
	if validate.UUIDv7("snapshot_id", snapshotID) != nil {
		return claim
	}
	claim.registered = true
	m.mu.Lock()
	defer m.mu.Unlock()
	pending := m.pending[snapshotID]
	if pending == nil {
		pending = &pendingSnapshot{claims: map[*SnapshotCreateClaim]struct{}{}}
		m.pending[snapshotID] = pending
	}
	pending.claims[claim] = struct{}{}
	return claim
}

// Release ends the claim. The pending entry of the snapshot ends with its
// last claim. Release is idempotent.
func (c *SnapshotCreateClaim) Release() {
	if !c.registered {
		return
	}
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	pending := c.m.pending[c.id]
	if pending == nil {
		return
	}
	delete(pending.claims, c)
	if len(pending.claims) == 0 {
		delete(c.m.pending, c.id)
	}
}

// usable reports whether a new create or export may read the snapshot.
func (s *snapshot) usable() bool {
	return s.rec.State == ownsandv1.SnapshotState_SNAPSHOT_STATE_READY && !s.deleting
}

func (s *snapshot) resources() *ownsandv1.Resources {
	return &ownsandv1.Resources{VcpuCount: s.rec.VCPUCount, MemoryMib: s.rec.MemoryMiB, DiskGib: s.rec.DiskGiB}
}

func (s *snapshot) entry() *ownsandv1.SnapshotStateEntry {
	return &ownsandv1.SnapshotStateEntry{
		SnapshotId:         s.rec.SnapshotID,
		SourceSandboxId:    s.rec.SourceSandboxID,
		State:              s.rec.State,
		GuestOs:            s.rec.GuestOS,
		Resources:          s.resources(),
		NetworkMode:        s.rec.NetworkMode,
		HasMemoryState:     s.rec.HasMemoryState,
		SizeBytes:          s.rec.SizeBytes,
		MacosHardwareModel: s.rec.MacOSHardwareModel,
	}
}

// statSnapshotContent checks the content directory of a published snapshot at
// startup. It is a variable so that a test can inject an access error other
// than not-exist, which a portable test cannot produce reliably.
var statSnapshotContent = os.Stat

func (m *Manager) loadSnapshots(removeIncomplete func(path string) error) error {
	return m.st.LoadSnapshots(func(data []byte) error {
		var rec SnapshotRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			return err
		}
		dir, err := m.st.SnapshotDir(rec.SnapshotID)
		if err != nil {
			return err
		}
		if rec.State != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			// A snapshot that was being taken when the agent stopped is
			// incomplete.
			return m.st.DeleteSnapshot(rec.SnapshotID)
		}
		content := filepath.Join(dir, contentDir)
		snap := &snapshot{rec: rec, dir: content}
		if _, err := statSnapshotContent(content); err != nil {
			// The record is published but the content cannot be confirmed:
			// either an interrupted or external removal deleted content/
			// and left the record, or the directory cannot be read. Keep
			// the copy unavailable, as a failed delete does at run time:
			// it stays in the state report, takes no reader, and a repeated
			// delete_snapshot removes it. Nothing is deleted here, so a
			// transient access error never destroys a copy that is intact.
			snap.deleting = true
			if errors.Is(err, os.ErrNotExist) {
				m.logger.Error("snapshot content directory is missing; the copy stays unavailable until it is deleted", "snapshot_id", rec.SnapshotID)
			} else {
				m.logger.Error("snapshot content directory cannot be checked; the copy stays unavailable until it is deleted", "snapshot_id", rec.SnapshotID, "error", err)
			}
		}
		m.snapshots[rec.SnapshotID] = snap
		return nil
	}, func(path string) {
		if err := removeIncomplete(path); err != nil {
			// The next startup retries cleanup if the directory remains.
			m.logger.Warn("remove unpublished snapshot failed", "snapshot_id", filepath.Base(path), "error", err)
		}
	}, func(path string, err error) {
		// The next startup retries cleanup if the archive remains.
		m.logger.Warn("remove abandoned snapshot transfer archive failed", "archive", filepath.Base(path), "error", err)
	})
}

// CreateSnapshot takes a snapshot of a running or paused sandbox. It claims
// the create itself, which protects it against a delete from the start of
// this call; a caller that receives the command earlier uses
// ClaimSnapshotCreate and CreateClaimedSnapshot.
func (m *Manager) CreateSnapshot(ctx context.Context, cmd *ownsandv1.CreateSnapshotCommand) (*ownsandv1.SnapshotStateEntry, error) {
	claim := m.ClaimSnapshotCreate(cmd.GetSnapshotId())
	defer claim.Release()
	return m.CreateClaimedSnapshot(ctx, cmd, claim)
}

// CreateClaimedSnapshot takes a snapshot of a running or paused sandbox for
// a create command whose receipt was registered with ClaimSnapshotCreate. A
// delete that arrived after the claim was taken, even before this call, makes
// the create return ABORTED without publishing. The caller releases the claim.
//
// A duplicate create of the same snapshot ID, each with its own claim, that
// waits for the sandbox lock while another create captures or publishes the
// snapshot returns the published snapshot, as before the claim existed. A
// duplicate that finds the capture running fails with FAILED_PRECONDITION.
func (m *Manager) CreateClaimedSnapshot(ctx context.Context, cmd *ownsandv1.CreateSnapshotCommand, claim *SnapshotCreateClaim) (*ownsandv1.SnapshotStateEntry, error) {
	if err := validate.UUIDv7("snapshot_id", cmd.GetSnapshotId()); err != nil {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	id := cmd.GetSnapshotId()
	m.mu.Lock()
	if snap := m.snapshots[id]; claimYieldsToSnapshot(claim, snap) {
		// Read the snapshot before the unlock: a delete writes
		// snap.deleting under m.mu.
		entry, err := existingSnapshotEntry(snap)
		m.mu.Unlock()
		return entry, err
	}
	if claim.deleted {
		m.mu.Unlock()
		return nil, m.abortedSnapshotError(id)
	}
	sandboxID := cmd.GetSandboxId()
	sb := m.sandboxes[sandboxID]
	if sb == nil {
		removing := m.removing
		m.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, m.canceledSnapshotError(id, err)
		}
		if removing {
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
		}
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "sandbox is unknown on this device")
	}
	m.mu.Unlock()
	m.hookMu.Lock()
	afterLookup := m.afterSnapshotLookup
	m.hookMu.Unlock()
	if afterLookup != nil {
		afterLookup(id)
	}
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	m.mu.Lock()
	// A duplicate create that waited for the sandbox lock finds the
	// snapshot that the first create published. A canceled claim can still
	// see the old entry marked for deletion. It cannot return a ready copy
	// that a later command published.
	if snap := m.snapshots[id]; claimYieldsToSnapshot(claim, snap) {
		// Read the snapshot before the unlock: a delete writes
		// snap.deleting under m.mu.
		entry, err := existingSnapshotEntry(snap)
		m.mu.Unlock()
		return entry, err
	}
	// A delete that arrived while this create waited for the lock, or
	// before it started, cancels it before anything is captured.
	deleted := claim.deleted
	m.mu.Unlock()
	if deleted {
		return nil, m.abortedSnapshotError(id)
	}
	// The cleanup of this function runs before the release, so the agent does not
	// restart for an update while the capture can still publish.
	release, err := m.reserveSavedStateCapture(sb)
	if err != nil {
		m.logger.Warn("snapshot refused", "snapshot_id", id, "sandbox_id", sandboxID, "error", err)
		return nil, err
	}
	defer release()
	if m.beforeSnapshotCapture != nil {
		m.beforeSnapshotCapture()
	}
	// Check cancellation, deletion and device removal before admitting a
	// fresh capture. Removal waits for sb.cmdMu through capture cleanup.
	m.mu.Lock()
	if claim.deleted {
		m.mu.Unlock()
		return nil, m.abortedSnapshotError(id)
	}
	if snap := m.snapshots[id]; snap != nil {
		entry, err := existingSnapshotEntry(snap)
		m.mu.Unlock()
		return entry, err
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return nil, m.canceledSnapshotError(id, err)
	}
	if m.removing {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	if m.sandboxes[sandboxID] != sb || sb.ending {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox is no longer available")
	}
	if sb.snapshotPausedVM != nil {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox pause is being recorded")
	}
	if sb.runtimeStateUncertain {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "confirm the sandbox state with pause or resume before taking a snapshot")
	}
	state, vm, guest, rec := sb.rec.State, sb.vm, sb.guest, sb.rec
	if state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING && state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox is %s", state)
	}
	fromSavedState := vm == nil && rec.SavedPause() && m.pauser != nil && !sb.restoreFailed
	if vm == nil && !fromSavedState {
		// A record kept live for a pending restart cleanup has no VM.
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox VM is not available")
	}
	// A sandbox at its maximum expiry takes no new capture, whether or not
	// Tick has started its end.
	if m.pastMaxDeadlineLocked(sb) {
		m.mu.Unlock()
		return nil, m.maxTTLSnapshotError(id)
	}
	pending := m.pending[id]
	if pending == nil || pending.capturing {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot is being created")
	}
	pending.capturing = true
	// The capture context ends on the command's cancellation and when Tick
	// ends the sandbox at its maximum TTL. Setting the cancel func in the
	// same critical section as the sb.ending check means that Tick either
	// rejected the admission above or cancels this capture.
	ctx, cancelCapture := context.WithCancel(ctx)
	sb.captureCancel = cancelCapture
	m.mu.Unlock()
	// The capture ends when this function returns, whether it published
	// the snapshot or not.
	defer func() {
		m.mu.Lock()
		pending.capturing = false
		sb.captureCancel = nil
		m.mu.Unlock()
		cancelCapture()
	}()
	dir, err := m.st.SnapshotDir(id)
	if err != nil {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	if err := removeDirIfExists(dir); err != nil {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "snapshot directory could not be prepared")
	}
	// The runtime writes below dir, so the owner must keep access to it also
	// under a umask that removes owner bits, such as 0100.
	if err := fsutil.MkdirAllWithOwnerAccess(dir, 0o700); err != nil {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "snapshot directory could not be created")
	}
	// Finish cleanup before releasing the capture reservation.
	published := false
	defer func() {
		if !published {
			m.removeUnpublishedSnapshot(claim)
		}
	}()
	m.logger.Info("snapshot creating", "snapshot_id", id, "sandbox_id", sandboxID)
	var info vmruntime.SnapshotInfo
	if fromSavedState {
		info, err = m.snapshotSavedState(ctx, &rec, filepath.Join(dir, contentDir))
	} else {
		info, err = m.rt.Snapshot(ctx, vm, filepath.Join(dir, contentDir))
		// Before the error and publication checks, because a failed or
		// canceled capture resumes the VM too.
		if state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING && snapshotSourceResumed(vm, info) {
			m.setGuestClockAfterResume(context.WithoutCancel(ctx), sandboxID, guest)
		}
	}
	if err != nil {
		if info.SourceStateUncertain || info.SourceState == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			m.recordSnapshotSourceOutcome(sb, vm, info)
		}
		if m.snapshotDeletedDuringCreate(claim) {
			m.logger.Error("snapshot failed", "snapshot_id", id, "sandbox_id", sandboxID, "error", err)
			return nil, m.abortedSnapshotError(id)
		}
		if ctx.Err() != nil {
			return nil, m.canceledSnapshotError(id, err)
		}
		m.logger.Error("snapshot failed", "snapshot_id", id, "sandbox_id", sandboxID, "error", err)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "snapshot could not be taken")
	}
	// A runtime can return success after ctx ended, for example when it
	// ignores the cancellation of its disk copy. The command result can no
	// longer reach the control plane, so the capture is not published.
	if m.snapshotDeletedDuringCreate(claim) {
		return nil, m.abortedSnapshotError(id)
	}
	if err := ctx.Err(); err != nil {
		return nil, m.canceledSnapshotError(id, err)
	}
	snap := &snapshot{dir: filepath.Join(dir, contentDir), rec: SnapshotRecord{
		SnapshotID:         cmd.GetSnapshotId(),
		SourceSandboxID:    cmd.GetSandboxId(),
		State:              ownsandv1.SnapshotState_SNAPSHOT_STATE_READY,
		GuestOS:            rec.GuestOS,
		VCPUCount:          rec.VCPUCount,
		MemoryMiB:          rec.MemoryMiB,
		DiskGiB:            rec.DiskGiB,
		NetworkMode:        rec.NetworkMode,
		HasMemoryState:     info.HasMemoryState,
		SizeBytes:          info.SizeBytes,
		MacOSHardwareModel: info.MacOSHardwareModel,
	}}
	saveErr := m.st.StageSnapshot(id, snap.rec)
	if saveErr == nil {
		m.hookMu.Lock()
		beforePublish := m.beforeSnapshotPublish
		m.hookMu.Unlock()
		if beforePublish != nil {
			beforePublish(id)
		}
	}
	// Publish on disk and in memory under the same lock as the delete check.
	// Until that point a restart treats any saved record as incomplete.
	m.mu.Lock()
	if claim.deleted {
		m.mu.Unlock()
		return nil, m.abortedSnapshotError(id)
	}
	// The same critical section checks the cancellation, so that a capture
	// whose context ended while the record was saved is never published.
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return nil, m.canceledSnapshotError(id, err)
	}
	// A capture that finishes at or after the maximum expiry is not
	// published, even when Tick has not yet canceled it or the sandbox
	// already began its idle teardown. A capture that finishes after only
	// the idle expiry still publishes. The record stays staged and the
	// unpublished cleanup removes it.
	if m.pastMaxDeadlineLocked(sb) {
		m.mu.Unlock()
		return nil, m.maxTTLSnapshotError(id)
	}
	if saveErr == nil {
		saveErr = m.st.PublishSnapshot(ctx, id)
	}
	if saveErr != nil && ctx.Err() != nil && errors.Is(saveErr, ctx.Err()) {
		// The publication stopped on the cancellation: the record stays
		// staged and the capture reports its cancellation.
		m.mu.Unlock()
		return nil, m.canceledSnapshotError(id, ctx.Err())
	}
	if saveErr != nil {
		m.mu.Unlock()
		m.logger.Error("snapshot record could not be saved", "snapshot_id", id, "error", saveErr)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "snapshot record could not be saved")
	}
	m.snapshots[id] = snap
	published = true
	m.mu.Unlock()
	m.logger.Info("snapshot ready", "snapshot_id", snap.rec.SnapshotID, "size_bytes", snap.rec.SizeBytes, "has_memory_state", snap.rec.HasMemoryState)
	return snap.entry(), nil
}

// snapshotSourceResumed reports whether the source VM of a runtime capture
// runs again after Snapshot returned: the runtime did not report it as paused
// or uncertain, and it did not exit.
func snapshotSourceResumed(vm vmruntime.VM, info vmruntime.SnapshotInfo) bool {
	if info.SourceStateUncertain || info.SourceState == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		return false
	}
	select {
	case <-vm.Exited():
		return false
	default:
		return true
	}
}

// recordSnapshotSourceOutcome retains the runtime outcome even when storage
// is unavailable. The caller holds sb.cmdMu. The snapshot command returns
// the capture error independently of pause reconciliation.
func (m *Manager) recordSnapshotSourceOutcome(sb *sandbox, vm vmruntime.VM, info vmruntime.SnapshotInfo) {
	m.mu.Lock()
	if info.SourceStateUncertain {
		sb.runtimeStateUncertain = true
	}
	if info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		m.mu.Unlock()
		return
	}
	sb.snapshotPausedVM = vm
	m.mu.Unlock()
	if err := m.reconcileSnapshotPause(sb); err != nil && !errors.Is(err, errSandboxGone) {
		m.logger.Error("sandbox paused by a failed snapshot could not be recorded as paused", "sandbox_id", sb.rec.SandboxID, "error", err)
	}
}

// reconcileSnapshotPause retries or records a snapshot pause independently of
// pause and resume commands. The caller holds sb.cmdMu through publication.
func (m *Manager) reconcileSnapshotPause(sb *sandbox) error {
	m.mu.Lock()
	entry, err := m.reconcileSnapshotPauseLocked(sb)
	outbox := m.outbox
	m.mu.Unlock()
	if entry != nil {
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, entry)
	}
	return err
}

// reconcileSnapshotPauseLocked saves the new revision before exposing the
// pause. The caller holds both sb.cmdMu and m.mu. A later Tick can retry
// either storage write while the same VM and sandbox still own the pause.
func (m *Manager) reconcileSnapshotPauseLocked(sb *sandbox) (*ownsandv1.SandboxStateEntry, error) {
	vm := sb.snapshotPausedVM
	if vm == nil {
		return nil, nil
	}
	if m.closed || m.removing || sb.ending || sb.vmExitPending ||
		m.sandboxes[sb.rec.SandboxID] != sb || sb.vm != vm ||
		sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING ||
		sb.endReasonAt(m.now()) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		return nil, errSandboxGone
	}
	// A VM that exited is not paused: drop the pending pause, so that the
	// exit watcher derives the end reason from the original record. A pending
	// pause would suspend the idle deadline and turn IDLE_TTL_EXPIRED into
	// LOST_ON_DEVICE.
	select {
	case <-vm.Exited():
		sb.snapshotPausedVM = nil
		return nil, errSandboxGone
	default:
	}
	rec := sb.rec
	if err := m.commitLocked(&rec, func(r *Record) {
		r.State = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	}); err != nil {
		return nil, err
	}
	if m.afterSnapshotPauseSave != nil {
		m.afterSnapshotPauseSave()
	}
	// The exit watcher waits for the command lock, but the VM can exit
	// while the store writes. Let the watcher publish the terminal update.
	// The tentative PAUSED record is already on disk, and a paused record
	// suspends the idle deadline. Save the record from before the pause again,
	// like restoreRecordLocked does for a direct pause: if the end that the
	// watcher starts cannot save its DELETING record and the agent restarts,
	// startup still derives IDLE_TTL_EXPIRED instead of LOST_ON_DEVICE from the
	// saved record. sb.rec still holds that record, because only the copy was
	// committed. No update is sent. The restore is best effort: when it fails,
	// the end of the watcher saves a newer record on its own.
	select {
	case <-vm.Exited():
		sb.snapshotPausedVM = nil
		m.logger.Error("sandbox VM exited while the snapshot pause was saved", "sandbox_id", sb.rec.SandboxID)
		if err := m.saveRecordLocked(&sb.rec); err != nil {
			m.logger.Warn("restore of the record before a snapshot pause that lost to a VM exit failed", "sandbox_id", sb.rec.SandboxID, "error", err)
		}
		return nil, errSandboxGone
	default:
	}
	// The maximum TTL can pass while the store writes, and it takes
	// precedence over a pending pause. Keep the pending pause, so that the
	// next Tick ends the sandbox on the normal TTL path with the right end
	// reason. That end saves a DELETING record with a newer revision, which
	// replaces the PAUSED record saved above. No PAUSED update is sent.
	if sb.endReasonAt(m.now()) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		return nil, errSandboxGone
	}
	sb.rec.State, sb.rec.Revision, sb.rec.Acked = rec.State, rec.Revision, rec.Acked
	sb.snapshotPausedVM = nil
	sb.pauseResumeSavePending = false
	sb.idleDirty = false
	return sb.rec.Entry(m.epoch), nil
}

// existingSnapshotEntry answers a create for a snapshot ID that the device
// already holds. A copy that a delete or a failed removal marked is not
// returned as ready: the create fails until the removal finished.
// The caller holds Manager.mu, because the function reads snap.deleting and
// snap.rec, which a delete and a removal change under it.
func existingSnapshotEntry(snap *snapshot) (*ownsandv1.SnapshotStateEntry, error) {
	if !snap.usable() {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot is being deleted")
	}
	return snap.entry(), nil
}

// claimYieldsToSnapshot reports whether a create returns the answer of the
// existing entry snap instead of continuing. A canceled claim does not yield
// to the cleanup entry of an unpublished create: it holds no copy, so the
// claim keeps its ABORTED result, and the entry stays for a later delete. A
// published copy marked for deletion still answers a canceled claim with its
// conflict error. The caller holds Manager.mu.
func claimYieldsToSnapshot(claim *SnapshotCreateClaim, snap *snapshot) bool {
	if snap == nil {
		return false
	}
	if claim.deleted && snap.unpublished {
		return false
	}
	return !claim.deleted || !snap.usable()
}

// snapshotDeletedDuringCreate reports whether a delete arrived after the
// create of claim was received.
func (m *Manager) snapshotDeletedDuringCreate(claim *SnapshotCreateClaim) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return claim.deleted
}

// removeUnpublishedSnapshot tracks a failed capture until cleanup succeeds.
// The capture reservation is still held. A delete that already canceled the
// claim expects DELETING, while other failed captures report FAILED.
func (m *Manager) removeUnpublishedSnapshot(claim *SnapshotCreateClaim) {
	m.mu.Lock()
	state := ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED
	if claim.deleted {
		state = ownsandv1.SnapshotState_SNAPSHOT_STATE_DELETING
	}
	snap := &snapshot{rec: SnapshotRecord{SnapshotID: claim.id, State: state}, deleting: true, unpublished: true}
	m.snapshots[claim.id] = snap
	m.mu.Unlock()

	// removeSnapshotEntry logs failures and leaves the entry for a later delete.
	_ = m.removeSnapshotEntry(snap)
}

func (m *Manager) canceledSnapshotError(id string, cause error) error {
	m.logger.Info("snapshot create aborted by a canceled command", "snapshot_id", id, "error", cause)
	return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "snapshot create was canceled")
}

// pastMaxDeadlineLocked reports whether sb reached its maximum expiry. The
// caller holds m.mu.
func (m *Manager) pastMaxDeadlineLocked(sb *sandbox) bool {
	return deadlinePassed(sb.rec.MaxDeadline, m.now())
}

func (m *Manager) maxTTLSnapshotError(id string) error {
	m.logger.Info("snapshot create aborted by the sandbox maximum expiry", "snapshot_id", id)
	return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "snapshot create was aborted by the sandbox maximum expiry")
}

func (m *Manager) abortedSnapshotError(id string) error {
	m.logger.Info("snapshot create aborted by a delete", "snapshot_id", id)
	return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "snapshot was deleted while it was being created")
}

// AcquireSnapshot returns the content directory of a ready local snapshot
// and keeps the snapshot from being deleted until release is called.
func (m *Manager) AcquireSnapshot(id string) (dir string, release func(), ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap, ok := m.snapshots[id]
	if !ok || !snap.usable() {
		return "", nil, false
	}
	snap.users++
	return snap.dir, m.snapshotReleaser(snap), true
}

// snapshotReleaser returns a function that ends one use of snap. The
// caller holds m.mu when it increments snap.users. The last use of a
// snapshot whose delete was deferred deletes it.
func (m *Manager) snapshotReleaser(snap *snapshot) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			snap.users--
			id := snap.rec.SnapshotID
			remove := snap.deleting && snap.users == 0 && m.snapshots[id] == snap
			m.mu.Unlock()
			if remove {
				// The command result was sent when the delete was deferred,
				// so a failure here is only logged. The entry stays in
				// m.snapshots (unusable), so the next state report lists the
				// copy and the control plane sends the delete again; the
				// copy also stays on disk until a restart reloads it.
				if err := m.removeSnapshotEntry(snap); err != nil {
					m.logger.Error("snapshot removal after its last reader failed; the copy stays in the state report", "snapshot_id", id)
				}
			}
		})
	}
}

// SetSnapshotRemovalHookForTest installs a hook that runs before stored or
// canceled snapshot files are removed. The hook may block to hold the
// removal at that point; a non-nil error fails the removal as a failed
// deletion of the directory would, and leaves the copy untouched. Pass nil to
// remove the hook.
func (m *Manager) SetSnapshotRemovalHookForTest(hook func(id string) error) {
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.removalHook = hook
}

// SetSnapshotLookupHookForTest installs a hook that runs after the source
// lookup and before the snapshot command locks the sandbox.
func (m *Manager) SetSnapshotLookupHookForTest(hook func(id string)) {
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.afterSnapshotLookup = hook
}

// SetSnapshotPublishHookForTest installs a hook that runs after staging a
// capture record and before checking whether the capture can publish.
func (m *Manager) SetSnapshotPublishHookForTest(hook func(id string)) {
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.beforeSnapshotPublish = hook
}

// SetSnapshotImportWaiterHookForTest installs a hook that runs after an
// import registers on a held lock, before it waits to acquire the lock.
func (m *Manager) SetSnapshotImportWaiterHookForTest(hook func(id string)) {
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.importWaiterHook = hook
}

// removeSnapshot deletes the stored record and content of a snapshot.
func (m *Manager) removeSnapshot(id string) error {
	if err := m.removeSnapshotFiles(id); err != nil {
		m.logger.Error("snapshot delete failed", "snapshot_id", id, "error", err)
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "snapshot could not be deleted")
	}
	m.logger.Info("snapshot deleted", "snapshot_id", id)
	return nil
}

func (m *Manager) removeSnapshotFiles(id string) error {
	m.hookMu.Lock()
	hook := m.removalHook
	m.hookMu.Unlock()
	if hook != nil {
		if err := hook(id); err != nil {
			return err
		}
	}
	return m.st.DeleteSnapshot(id)
}

// removeSnapshotEntry removes the stored record and content of snap and then
// its entry. The entry stays in m.snapshots, unusable, until the removal
// succeeded, so a failed removal is still reported and a repeated delete
// finds it. Removals of one snapshot run one at a time (snap.removeMu); a
// removal that finds the entry gone or replaced does nothing, so a second
// cleanup never deletes the content of a replacement copy.
func (m *Manager) removeSnapshotEntry(snap *snapshot) error {
	id := snap.rec.SnapshotID
	snap.removeMu.Lock()
	defer snap.removeMu.Unlock()
	m.mu.Lock()
	if m.snapshots[id] != snap || snap.users > 0 {
		// Another removal finished first, or a reader is still active; the
		// last reader removes the snapshot.
		m.mu.Unlock()
		return nil
	}
	snap.deleting = true
	m.mu.Unlock()
	if err := m.removeSnapshot(id); err != nil {
		return err
	}
	m.mu.Lock()
	if m.snapshots[id] == snap {
		delete(m.snapshots, id)
	}
	m.mu.Unlock()
	return nil
}

// PrepareSnapshotImport finishes the removal of a copy that a delete marked
// before an import replaces its content, so the import never overwrites a
// copy that is being removed or that a reader still reads. It fails with
// INTERNAL when the removal fails, with FAILED_PRECONDITION while a reader
// still uses the copy, and does nothing when the device holds no copy. The
// caller holds the import lock of id (LockSnapshotImport).
func (m *Manager) PrepareSnapshotImport(id string) error {
	m.mu.Lock()
	snap, ok := m.snapshots[id]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	if snap.usable() {
		m.mu.Unlock()
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot is already ready on this device")
	}
	if snap.users > 0 {
		m.mu.Unlock()
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot is being deleted and still read")
	}
	m.mu.Unlock()
	return m.removeSnapshotEntry(snap)
}

// DeleteSnapshot deletes the local copy of a snapshot whose record the
// control plane deleted. It succeeds when the device holds no copy. The copy
// stays in the state report, unusable, until its removal succeeded: a removal
// failure returns INTERNAL and a repeated delete retries it. While
// a create or an export reads the copy, the snapshot takes no new users and
// the last of the current users deletes it; the command succeeds at once,
// because the control plane sends it only once while the agent channel
// stays connected. The delete cancels every pending create claim for this
// snapshot ID, even when a copy already exists. A canceled create that
// still needs to capture the snapshot returns ABORTED without publishing.
// A duplicate that finds the copy marked for deletion returns
// FAILED_PRECONDITION.
func (m *Manager) DeleteSnapshot(cmd *ownsandv1.DeleteSnapshotCommand) error {
	return m.ReceiveSnapshotDelete(cmd)()
}

// ReceiveSnapshotDelete cancels the claims and marks the copy that exist at
// receipt. The command worker calls the returned function to complete the
// command, including any disk removal.
func (m *Manager) ReceiveSnapshotDelete(cmd *ownsandv1.DeleteSnapshotCommand) func() error {
	id := cmd.GetSnapshotId()
	if err := validate.UUIDv7("snapshot_id", id); err != nil {
		return func() error { return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err) }
	}
	m.mu.Lock()
	creates := 0
	if pending := m.pending[id]; pending != nil {
		for claim := range pending.claims {
			claim.deleted = true
		}
		creates = len(pending.claims)
	}
	snap := m.snapshots[id]
	var users int
	if snap != nil {
		snap.deleting = true
		users = snap.users
	}
	m.mu.Unlock()
	return func() error {
		switch {
		case snap == nil:
			if creates > 0 {
				m.logger.Info("snapshot delete recorded during its create", "snapshot_id", id, "creates", creates)
			}
			return nil
		case users > 0:
			m.logger.Info("snapshot delete deferred until its readers end", "snapshot_id", id, "users", users)
			return nil
		default:
			return m.removeSnapshotEntry(snap)
		}
	}
}

// SnapshotContent returns the content directory and entry of a ready local
// snapshot.
func (m *Manager) SnapshotContent(id string) (string, *ownsandv1.SnapshotStateEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap, ok := m.snapshots[id]
	if !ok || !snap.usable() {
		return "", nil, false
	}
	return snap.dir, snap.entry(), true
}

// HasSnapshot reports whether a snapshot record exists.
func (m *Manager) HasSnapshot(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.snapshots[id]
	return ok
}

// importLock is the lock of one snapshot ID. held is a one-slot semaphore, so
// that a waiting import can give up when its context ends. refs counts the
// imports that hold or wait for the lock and is guarded by Manager.mu; the
// entry leaves Manager.importLocks when it reaches zero.
type importLock struct {
	held chan struct{}
	refs int
}

// LockSnapshotImport serializes the imports of one snapshot ID on the
// device: it blocks until no other import of that ID holds the lock, and the
// returned function releases it. Imports of different IDs do not block each
// other. The caller holds the lock from its check for a ready copy until the
// copy is published with AddImportedSnapshot or its partial content is
// removed, so that a second import of the same ID sees the published copy
// (and reuses it) or the cleaned destination, and never deletes or rewrites
// content that another import publishes. The wait ends with an
// ABORTED error when ctx ends first, and a ctx that already ended returns
// ABORTED even when the lock is free.
func (m *Manager) LockSnapshotImport(ctx context.Context, id string) (func(), error) {
	m.mu.Lock()
	l := m.importLocks[id]
	if l == nil {
		l = &importLock{held: make(chan struct{}, 1)}
		m.importLocks[id] = l
	}
	l.refs++
	held := len(l.held) != 0
	m.mu.Unlock()
	if held {
		m.hookMu.Lock()
		hook := m.importWaiterHook
		m.hookMu.Unlock()
		if hook != nil {
			hook(id)
		}
	}
	drop := func() {
		m.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(m.importLocks, id)
		}
		m.mu.Unlock()
	}
	select {
	case l.held <- struct{}{}:
		// select picks a ready case at random, so a free lock and a context
		// that already ended can both be ready and the lock can win. An import
		// whose context ended must not proceed: give the token back and abort.
		if ctx.Err() != nil {
			<-l.held
			drop()
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "snapshot import was canceled before it acquired the snapshot lock")
		}
	case <-ctx.Done():
		drop()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "snapshot import was canceled while it waited for another import of the same snapshot")
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			<-l.held
			drop()
		})
	}, nil
}

// errImportRefusedRemoving is the refusal of a snapshot import once the
// device removal started.
func errImportRefusedRemoving() *CommandError {
	return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "the device is being removed; snapshot imports are refused")
}

// BeginSnapshotImport registers a snapshot import with the device-removal
// fence before the import changes any snapshot directory. It refuses with
// FAILED_PRECONDITION once RemoveAll started. The caller calls the returned
// function after its last snapshot write, including the removal of partial
// content. RemoveAll waits for every registered import, so that an import
// either published before the removal (and the removal deletes it) or is
// refused and writes nothing.
func (m *Manager) BeginSnapshotImport() (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.removing {
		return nil, errImportRefusedRemoving()
	}
	m.imports++
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.imports--
			if m.imports == 0 && m.importsDrained != nil {
				close(m.importsDrained)
				m.importsDrained = nil
			}
		})
	}, nil
}

// fenceSnapshotImports sets the device-removal fence and waits until the
// registered snapshot imports ended. The wait ends with ctx; the fence stays
// set then, and the retry of the removal waits again. The imports end
// promptly because the removal cancels the channel context of their
// commands.
func (m *Manager) fenceSnapshotImports(ctx context.Context) error {
	m.mu.Lock()
	if !m.removing {
		m.removing = true
		close(m.removalStarted)
	}
	if m.imports == 0 {
		m.mu.Unlock()
		return nil
	}
	if m.importsDrained == nil {
		m.importsDrained = make(chan struct{})
	}
	drained := m.importsDrained
	m.mu.Unlock()
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ImportDir returns the snapshot directory that an import fills; its
// content goes into the "content" subdirectory.
func (m *Manager) ImportDir(id string) (string, error) {
	return m.st.SnapshotDir(id)
}

// AddImportedSnapshot records an imported snapshot as ready after its
// content was verified and extracted into ImportDir(id)/content. The removal
// check, staging and publication run under mu. The final context check runs
// before promotion, so startup ignores abandoned staging even if the caller
// cannot remove the directory. Once promoted, the record is also installed
// in memory.
func (m *Manager) AddImportedSnapshot(ctx context.Context, entry *ownsandv1.SnapshotStateEntry) (*ownsandv1.SnapshotStateEntry, error) {
	dir, err := m.st.SnapshotDir(entry.GetSnapshotId())
	if err != nil {
		return nil, err
	}
	snap := &snapshot{dir: filepath.Join(dir, contentDir), rec: SnapshotRecord{
		SnapshotID:         entry.GetSnapshotId(),
		SourceSandboxID:    entry.GetSourceSandboxId(),
		State:              ownsandv1.SnapshotState_SNAPSHOT_STATE_READY,
		GuestOS:            entry.GetGuestOs(),
		VCPUCount:          entry.GetResources().GetVcpuCount(),
		MemoryMiB:          entry.GetResources().GetMemoryMib(),
		DiskGiB:            entry.GetResources().GetDiskGib(),
		NetworkMode:        entry.GetNetworkMode(),
		HasMemoryState:     entry.GetHasMemoryState(),
		SizeBytes:          entry.GetSizeBytes(),
		MacOSHardwareModel: entry.GetMacosHardwareModel(),
	}}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.removing {
		return nil, errImportRefusedRemoving()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.st.StageSnapshot(snap.rec.SnapshotID, snap.rec); err != nil {
		return nil, fmt.Errorf("sandboxes: stage imported snapshot: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.st.PublishSnapshot(ctx, snap.rec.SnapshotID); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("sandboxes: publish imported snapshot: %w", err)
	}
	m.snapshots[snap.rec.SnapshotID] = snap
	return snap.entry(), nil
}

// MacOSHardwareModels returns the distinct hardware models of the usable
// local macOS snapshots.
func (m *Manager) MacOSHardwareModels() [][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	var models [][]byte
	seen := map[string]bool{}
	for _, snap := range m.snapshots {
		model := snap.rec.MacOSHardwareModel
		if !snap.usable() || snap.rec.GuestOS != ownsandv1.GuestOs_GUEST_OS_MACOS || len(model) == 0 || seen[string(model)] {
			continue
		}
		seen[string(model)] = true
		models = append(models, model)
	}
	return models
}
