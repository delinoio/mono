// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/snapxfer"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func commandKind(cmd *ownsandv1.AgentCommand) string {
	switch cmd.GetCommand().(type) {
	case *ownsandv1.AgentCommand_CreateSandbox:
		return "create_sandbox"
	case *ownsandv1.AgentCommand_ClaimWarmSandbox:
		return "claim_warm_sandbox"
	case *ownsandv1.AgentCommand_DeleteSandbox:
		return "delete_sandbox"
	case *ownsandv1.AgentCommand_PauseSandbox:
		return "pause_sandbox"
	case *ownsandv1.AgentCommand_ResumeSandbox:
		return "resume_sandbox"
	case *ownsandv1.AgentCommand_FenceResume:
		return "fence_resume"
	case *ownsandv1.AgentCommand_CreateSnapshot:
		return "create_snapshot"
	case *ownsandv1.AgentCommand_ExportSnapshot:
		return "export_snapshot"
	case *ownsandv1.AgentCommand_ImportSnapshot:
		return "import_snapshot"
	case *ownsandv1.AgentCommand_CleanUp:
		return "clean_up"
	case *ownsandv1.AgentCommand_UpdateAgent:
		return "update_agent"
	case *ownsandv1.AgentCommand_DeleteSnapshot:
		return "delete_snapshot"
	case *ownsandv1.AgentCommand_WithdrawAgentUpdate:
		return "withdraw_agent_update"
	}
	return "unknown"
}

// isUpdateCommand reports whether cmd takes an update order.
func isUpdateCommand(cmd *ownsandv1.AgentCommand) bool {
	switch cmd.GetCommand().(type) {
	case *ownsandv1.AgentCommand_UpdateAgent, *ownsandv1.AgentCommand_WithdrawAgentUpdate:
		return true
	}
	return false
}

// updateCommandError preserves the codes and fixed messages of known update
// errors. Other errors go through the generic command error fallback.
func updateCommandError(err error) error {
	for _, known := range []struct {
		cause error
		code  ownsandv1.ErrorCode
	}{
		{update.ErrInstalling, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		{update.ErrRunningRevoked, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		{update.ErrRemoving, ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION},
		{update.ErrSuperseded, ownsandv1.ErrorCode_ERROR_CODE_ABORTED},
		{update.ErrRemovalAborted, ownsandv1.ErrorCode_ERROR_CODE_ABORTED},
		{update.ErrRevoked, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrHashMismatch, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrBadSignature, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrManifestNoSequence, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrManifestRollback, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{update.ErrNoArtifact, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
	} {
		if errors.Is(err, known.cause) {
			return &sandboxes.CommandError{Code: known.code, Message: known.cause.Error()}
		}
	}
	return err
}

func errorDetail(err error) *ownsandv1.ErrorDetail {
	var ce *sandboxes.CommandError
	if errors.As(err, &ce) {
		return ce.Detail()
	}
	return &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "agent command failed"}
}

// handleCommand runs one command and sends its result on the channel that is
// current when the command ends. A result that cannot be sent is lost; the
// control plane then learns the state from the next state report.
//
// chanCtx ends with the channel connection that delivered the command; agentCtx
// ends only when the agent stops, installs an update or removes the device.
// Commands that change a sandbox belong to the device and run on agentCtx, so
// that a channel loss does not cancel them (a canceled create would record the
// sandbox as failed). Snapshot creation stays on chanCtx: a pending capture is
// not in the state report, so the control plane marks it FAILED on reconnect,
// and no update message reports a late completion. Snapshot transfers and
// agent updates are bound to one channel in the control plane and end with
// chanCtx. Remove this limit when pending snapshots are reported and
// completion has its own update path.
//
// order is the update order that dispatch took when it received an update or
// withdrawal command; it is zero for every other command.
func (a *Agent) handleCommand(chanCtx, agentCtx context.Context, cmd *ownsandv1.AgentCommand, order uint64) {
	a.handleReceivedCommand(chanCtx, agentCtx, cmd, order, a.receiveCommand(cmd))
}

type commandReceipt struct {
	sandboxCreate      func(context.Context) (*ownsandv1.SandboxStateEntry, error)
	snapshotCreate     *sandboxes.SnapshotCreateClaim
	snapshotDelete     func() error
	sandboxCommandDone chan struct{}
}

// receiveCommand registers commands in channel receive order, before their workers start.
func (a *Agent) receiveCommand(cmd *ownsandv1.AgentCommand) commandReceipt {
	switch c := cmd.GetCommand().(type) {
	case *ownsandv1.AgentCommand_CreateSandbox:
		return commandReceipt{sandboxCreate: a.Sandboxes.ReceiveCreate(c.CreateSandbox)}
	case *ownsandv1.AgentCommand_CreateSnapshot:
		return commandReceipt{snapshotCreate: a.Sandboxes.ClaimSnapshotCreate(c.CreateSnapshot.GetSnapshotId())}
	case *ownsandv1.AgentCommand_DeleteSnapshot:
		return commandReceipt{snapshotDelete: a.Sandboxes.ReceiveSnapshotDelete(c.DeleteSnapshot)}
	case *ownsandv1.AgentCommand_PauseSandbox, *ownsandv1.AgentCommand_ResumeSandbox:
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.pauseResumeCommands == nil {
			a.pauseResumeCommands = make(map[string]chan struct{})
		}
		done := make(chan struct{})
		a.pauseResumeCommands[cmd.GetCommandId()] = done
		return commandReceipt{sandboxCommandDone: done}
	default:
		return commandReceipt{}
	}
}

func (a *Agent) handleReceivedCommand(chanCtx, agentCtx context.Context, cmd *ownsandv1.AgentCommand, order uint64, receipt commandReceipt) {
	if receipt.sandboxCommandDone != nil {
		defer func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			delete(a.pauseResumeCommands, cmd.GetCommandId())
			close(receipt.sandboxCommandDone)
		}()
	}
	if receipt.snapshotCreate != nil {
		defer receipt.snapshotCreate.Release()
	}
	kind := commandKind(cmd)
	logger := a.logger.With("command_id", cmd.GetCommandId(), "command", kind)
	logger.Info("command received")
	res := &ownsandv1.AgentCommandResult{CommandId: cmd.GetCommandId()}
	var err error
	switch c := cmd.GetCommand().(type) {
	case *ownsandv1.AgentCommand_CreateSandbox:
		var e *ownsandv1.SandboxStateEntry
		e, err = receipt.sandboxCreate(agentCtx)
		if e != nil {
			res.Result = &ownsandv1.AgentCommandResult_CreateSandbox{CreateSandbox: &ownsandv1.CreateSandboxResult{Sandbox: e}}
		}
	case *ownsandv1.AgentCommand_ClaimWarmSandbox:
		var e *ownsandv1.SandboxStateEntry
		e, err = a.Sandboxes.ClaimWarmSandbox(c.ClaimWarmSandbox)
		setSandboxResult(res, e)
	case *ownsandv1.AgentCommand_DeleteSandbox:
		var e *ownsandv1.SandboxStateEntry
		e, err = a.Sandboxes.Delete(agentCtx, c.DeleteSandbox)
		setSandboxResult(res, e)
	case *ownsandv1.AgentCommand_PauseSandbox:
		var e *ownsandv1.SandboxStateEntry
		e, err = a.Sandboxes.Pause(agentCtx, c.PauseSandbox)
		setSandboxResult(res, e)
	case *ownsandv1.AgentCommand_ResumeSandbox:
		var e *ownsandv1.SandboxStateEntry
		e, err = a.Sandboxes.Resume(agentCtx, c.ResumeSandbox)
		setSandboxResult(res, e)
	case *ownsandv1.AgentCommand_FenceResume:
		var result *ownsandv1.FenceResumeResult
		result, err = a.fenceResume(chanCtx, c.FenceResume)
		if result != nil {
			res.Result = &ownsandv1.AgentCommandResult_FenceResume{FenceResume: result}
		}
	case *ownsandv1.AgentCommand_CreateSnapshot:
		var e *ownsandv1.SnapshotStateEntry
		e, err = a.Sandboxes.CreateClaimedSnapshot(chanCtx, c.CreateSnapshot, receipt.snapshotCreate)
		if e != nil {
			res.Result = &ownsandv1.AgentCommandResult_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotResult{Snapshot: e}}
		}
	case *ownsandv1.AgentCommand_ExportSnapshot:
		var r *ownsandv1.ExportSnapshotResult
		r, err = a.exportSnapshot(context.WithValue(chanCtx, exportAttemptKey{}, cmd.GetCommandId()), c.ExportSnapshot)
		if r != nil {
			res.Result = &ownsandv1.AgentCommandResult_ExportSnapshot{ExportSnapshot: r}
		}
	case *ownsandv1.AgentCommand_ImportSnapshot:
		var e *ownsandv1.SnapshotStateEntry
		e, err = a.importSnapshot(chanCtx, c.ImportSnapshot)
		if interruption := snapshotImportInterruption(err); interruption != nil {
			err = interruption
		}
		if e != nil {
			res.Result = &ownsandv1.AgentCommandResult_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotResult{Snapshot: e}}
		}
	case *ownsandv1.AgentCommand_CleanUp:
		logger.Info("clean-up command: removing the device")
		a.send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: res}})
		a.requestRemoval()
		return
	case *ownsandv1.AgentCommand_UpdateAgent:
		err = a.updater.HandleOrdered(chanCtx, c.UpdateAgent, order)
	case *ownsandv1.AgentCommand_WithdrawAgentUpdate:
		err = a.updater.WithdrawOrdered(order)
	case *ownsandv1.AgentCommand_DeleteSnapshot:
		err = receipt.snapshotDelete()
	default:
		err = &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED, Message: "unknown command"}
	}
	if err != nil {
		resultErr := err
		if isUpdateCommand(cmd) {
			resultErr = updateCommandError(err)
		}
		res.Error = errorDetail(resultErr)
		logger.Warn("command failed", "code", res.Error.GetCode().String(), "error", err)
	} else {
		logger.Info("command succeeded")
	}
	if !a.send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: res}}) {
		// The control plane recovers the outcome from the next state report or
		// sandbox update.
		logger.Warn("command result not sent")
	}
}

// fenceResume waits for a received pause or resume, including one from a closed
// channel. The server sends each command ID once. The reader registers it
// before it can receive a fence on that stream. A replacement stream starts
// after the old reader exits, so a command absent here cannot arrive later.
func (a *Agent) fenceResume(ctx context.Context, cmd *ownsandv1.FenceResumeCommand) (*ownsandv1.FenceResumeResult, error) {
	a.mu.Lock()
	done := a.pauseResumeCommands[cmd.GetResumeCommandId()]
	a.mu.Unlock()
	if done != nil {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "the sandbox command is still in progress"}
		}
	}
	entry, known := a.Sandboxes.PauseResumeFenceEntry(cmd.GetSandboxId())
	if !known {
		return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, Message: "sandbox is unknown on this device"}
	}
	return &ownsandv1.FenceResumeResult{ResumeCommandId: cmd.GetResumeCommandId(), Sandbox: entry}, nil
}

func setSandboxResult(res *ownsandv1.AgentCommandResult, e *ownsandv1.SandboxStateEntry) {
	if e != nil {
		res.Result = &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{Sandbox: e}}
	}
}

// beginTransfer reserves the device for one snapshot export or import. Once
// the update installation started it fails with UNAVAILABLE, so the caller
// retries after the agent restarted.
func (a *Agent) beginTransfer() (func(), error) {
	end, err := a.updater.BeginTransfer()
	if err != nil {
		return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: err.Error()}
	}
	return end, nil
}

func (a *Agent) exportSnapshot(ctx context.Context, cmd *ownsandv1.ExportSnapshotCommand) (*ownsandv1.ExportSnapshotResult, error) {
	// Register with the device-removal fence before any snapshot acquisition
	// or temporary archive. The device removal cancels the registered exports
	// and waits for them to end before it wipes the local data, and it
	// refuses new ones. The registration ends last, after the archive was
	// closed and deleted.
	ctx, endRemovalFence, err := a.exports.begin(ctx)
	if err != nil {
		a.logger.Warn("snapshot export refused", "snapshot_id", cmd.GetSnapshotId(), "error", err)
		return nil, err
	}
	defer endRemovalFence()
	dir, release, ok := a.Sandboxes.AcquireSnapshot(cmd.GetSnapshotId())
	if !ok {
		return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, Message: "snapshot is not ready on this device"}
	}
	end, err := a.beginTransfer()
	if err != nil {
		a.logger.Warn("snapshot export refused", "snapshot_id", cmd.GetSnapshotId(), "error", err)
		release()
		return nil, err
	}
	defer end()
	// The last reader may have to delete the snapshot before the updater can install.
	defer release()
	parts, size, err := a.transfer.Export(ctx, cmd.GetSnapshotId(), dir, cmd.GetPartSizeBytes())
	if err != nil {
		var tooMany *snapxfer.TooManyPartsError
		if errors.As(err, &tooMany) {
			a.logger.Error("snapshot export failed", "snapshot_id", cmd.GetSnapshotId(), "part_count", tooMany.PartCount, "limit", tooMany.Limit, "error", err)
			return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: fmt.Sprintf("snapshot needs %d parts; the limit is %d", tooMany.PartCount, tooMany.Limit)}
		}
		a.logger.Error("snapshot export failed", "snapshot_id", cmd.GetSnapshotId(), "error", err)
		switch {
		case errors.Is(err, snapxfer.ErrInsufficientExportSpace):
			return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "not enough free disk space for the snapshot export"}
		case snapxfer.IsOutOfSpace(err):
			return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "snapshot export ran out of local disk space"}
		default:
			return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "snapshot export failed"}
		}
	}
	a.logger.Info("snapshot exported", "snapshot_id", cmd.GetSnapshotId(), "part_count", len(parts), "size_bytes", size)
	return &ownsandv1.ExportSnapshotResult{Parts: parts, SizeBytes: size}, nil
}

// snapshotImportInterruption reports the context status without exposing
// details from wrapped transfer errors.
func snapshotImportInterruption(err error) *sandboxes.CommandError {
	switch {
	case errors.Is(err, context.Canceled):
		return &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_CANCELED, Message: "snapshot import canceled"}
	case errors.Is(err, context.DeadlineExceeded):
		return &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_DEADLINE_EXCEEDED, Message: "snapshot import deadline exceeded"}
	default:
		return nil
	}
}

// snapshotImportFailure maps a non-context transfer error to a command
// error. A failure of the local filesystem says nothing about the data that
// came from the network, so it is not DATA_LOSS: a full disk or an exceeded
// quota is RESOURCE_EXHAUSTED, and any other local failure is INTERNAL. The
// messages never carry the error text, which could name a path or a URL.
func snapshotImportFailure(err error) *sandboxes.CommandError {
	if snapxfer.IsOutOfSpace(err) {
		return &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "snapshot import ran out of local disk space"}
	}
	var local *snapxfer.LocalError
	if errors.As(err, &local) {
		return &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "snapshot import failed on a local filesystem error"}
	}
	return &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_DATA_LOSS, Message: "snapshot import failed its download or hash check"}
}

// snapshotPublishFailure maps a non-context failure of the content flush,
// record staging or promotion of an imported snapshot. A full disk or an
// exceeded quota is RESOURCE_EXHAUSTED, as during transfer. The message
// never carries the error text, which names a state path. It returns nil for
// every other failure, which keeps its own status.
func snapshotPublishFailure(err error) *sandboxes.CommandError {
	if snapxfer.IsDiskExhausted(err) {
		return &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "snapshot import ran out of local disk space"}
	}
	return nil
}

// importSnapshot downloads, verifies and publishes a snapshot copy. Imports
// of the same snapshot ID run one at a time (LockSnapshotImport), so that:
//
//   - the ready check, the removal of leftovers, the download, the extraction
//     into the snapshot directory and the publication form one critical
//     section for the ID;
//   - a command that waited for the lock finds the copy that the earlier
//     command published and returns it without a second download;
//   - a failed import removes the snapshot directory only while it holds the
//     lock and before any copy was published, so it never deletes a copy
//     that a ready entry points to.
//
// Imports of different IDs, and every other command, stay concurrent.
func (a *Agent) importSnapshot(ctx context.Context, cmd *ownsandv1.ImportSnapshotCommand) (*ownsandv1.SnapshotStateEntry, error) {
	entry := cmd.GetSnapshot()
	if err := validate.UUIDv7("snapshot_id", entry.GetSnapshotId()); err != nil {
		return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, Message: err.Error()}
	}
	snapshotID := entry.GetSnapshotId()
	// Register with the device-removal fence before any lock wait, transfer
	// write or directory change. The device removal waits for the registered
	// imports before it wipes the local data and refuses new ones, so that
	// no import creates snapshot metadata or directories after the wipe. The
	// registration ends last, after the deferred cleanup of partial content.
	endRemovalFence, err := a.Sandboxes.BeginSnapshotImport()
	if err != nil {
		a.logger.Warn("snapshot import refused", "snapshot_id", snapshotID, "error", err)
		return nil, err
	}
	defer endRemovalFence()
	unlock, err := a.Sandboxes.LockSnapshotImport(ctx, snapshotID)
	if err != nil {
		a.logger.Warn("snapshot import stopped while it waited for another import of the same snapshot", "snapshot_id", snapshotID, "error", err)
		return nil, err
	}
	defer unlock()
	// Check for a ready copy only after the lock: an import that held the
	// lock before may have published it while this command waited.
	if _, e, ok := a.Sandboxes.SnapshotContent(snapshotID); ok {
		return e, nil
	}
	// Reserve the device against the update installation before the removal
	// of a stale copy, any transfer I/O or any import directory change. The
	// cached-copy answer above needs no reservation: it only reads the entry.
	// The removal below changes the import directory and the manager entry,
	// so an installation that already started must refuse the import before
	// it, and one that is queued waits for the removal and the import.
	end, err := a.beginTransfer()
	if err != nil {
		a.logger.Warn("snapshot import refused", "snapshot_id", snapshotID, "error", err)
		return nil, err
	}
	defer end()
	// A copy that a delete marked, or whose removal failed, is removed before
	// the import writes into its directory.
	if err := a.Sandboxes.PrepareSnapshotImport(snapshotID); err != nil {
		a.logger.Warn("snapshot import refused while an earlier copy is being deleted", "snapshot_id", snapshotID, "error", err)
		return nil, err
	}
	if entry.GetGuestOs() == ownsandv1.GuestOs_GUEST_OS_MACOS {
		// A macOS snapshot boots only on a Mac that supports its hardware
		// model; check it again before the download.
		checker, ok := a.rt.(vmruntime.MacOSHardwareModelChecker)
		if !ok || !checker.MacOSHardwareModelSupported(entry.GetMacosHardwareModel()) {
			return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "this device does not support the macOS hardware model of the snapshot"}
		}
	}
	var total int64
	for _, p := range cmd.GetParts() {
		// A total outside int64 fits no disk, and a wrapped sum would pass the
		// check below, so it is refused also when the free disk is unknown.
		size := p.GetSizeBytes()
		if size < 0 || size > math.MaxInt64-total {
			a.logger.Warn("snapshot import refused for unrepresentable part sizes", "snapshot_id", snapshotID, "part_number", p.GetPartNumber(), "size_bytes", size)
			return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "snapshot part sizes are out of range"}
		}
		total += size
	}
	// total > free/2 means free < 2*total, without a product that can wrap.
	if free, err := a.opts.FreeDisk(); err == nil && total > free/2 {
		return nil, &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "not enough free disk space for the snapshot import"}
	}
	dir, err := a.Sandboxes.ImportDir(snapshotID)
	if err != nil {
		return nil, err
	}
	// published becomes true once the ready entry points to the content. Until
	// then the directory holds only this import's partial output, so every
	// failure path removes it (the staging directory lives inside it). The
	// removal runs before unlock, because defers run last in, first out.
	published := false
	defer func() {
		if !published {
			if err := fsutil.RemoveAll(dir); err != nil {
				a.logger.Error("unpublished snapshot cleanup failed", "snapshot_id", snapshotID, "error", err)
			}
		}
	}()
	// Remove leftovers of an earlier attempt that a crash interrupted. No
	// ready copy exists here: the check above ran under the lock.
	if err := fsutil.RemoveAll(dir); err != nil {
		return nil, fmt.Errorf("remove stale snapshot import: %w", err)
	}
	if err := a.transfer.Import(ctx, snapshotID, cmd.GetParts(), filepath.Join(dir, "content")); err != nil {
		if interruption := snapshotImportInterruption(err); interruption != nil {
			a.logger.Warn("snapshot import interrupted during transfer", "snapshot_id", snapshotID, "error", interruption)
			return nil, err
		}
		a.logger.Error("snapshot import failed", "snapshot_id", snapshotID, "error", err)
		return nil, snapshotImportFailure(err)
	}
	if a.beforeSnapshotPublishHook != nil {
		a.beforeSnapshotPublishHook()
	}
	e, err := a.Sandboxes.AddImportedSnapshot(ctx, entry)
	if err != nil {
		loggedErr := err
		interruption := snapshotImportInterruption(err)
		if interruption != nil {
			loggedErr = interruption
		}
		a.logger.Warn("snapshot import stopped before publication", "snapshot_id", snapshotID, "error", loggedErr)
		// A context error stays as it is; a full disk or an exceeded quota
		// during the content flush, record staging or promotion is RESOURCE_EXHAUSTED.
		if interruption == nil {
			if exhausted := snapshotPublishFailure(err); exhausted != nil {
				return nil, exhausted
			}
		}
		return nil, err
	}
	published = true
	a.logger.Info("snapshot imported", "snapshot_id", snapshotID)
	return e, nil
}
