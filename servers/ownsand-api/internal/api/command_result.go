// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// handleCommandResult applies the effect of a command result and hands it
// to a waiting RPC.
func (s *Service) handleCommandResult(ctx context.Context, conn *hub.Conn, res *ownsandv1.AgentCommandResult) {
	info, outcome := s.commands.take(res.GetCommandId(), conn.DeviceID, s.commandRetentionNow(), s.commandGrace())
	log := s.Logger.With(slog.String("device_id", conn.DeviceID), slog.String("command_id", res.GetCommandId()), slog.String("channel_id", conn.ID))
	if outcome == takeWrongDevice {
		// The record stays for the device that the command was sent to.
		log.WarnContext(ctx, "agent_command_result_wrong_device")
		return
	}
	if outcome == takeUnknown && s.logExpiredExportResult(ctx, conn, res, log) {
		return
	}
	if info.kind == cmdImportSnapshot && res.GetError() == nil && res.GetImportSnapshot() == nil {
		// Only the import result variant confirms the import; an empty one is
		// enough. Handle any other result without an error as a failed import,
		// so that no copy is recorded and the waiting create fails.
		log.WarnContext(ctx, "snapshot_import_result_invalid", slog.String("snapshot_id", info.snapshotID))
		res = &ownsandv1.AgentCommandResult{CommandId: res.GetCommandId(), Error: &ownsandv1.ErrorDetail{
			Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "the import command returned no import result",
		}}
	}
	if info.kind == cmdImportSnapshot {
		// The import result is terminal, so the import ends when the server
		// accepts it: a download URL request that arrives while the result is
		// applied or delivered must no longer be signed. Retention still
		// treats a successful import as pending until its copy is recorded.
		if res.GetError() == nil {
			defer s.imports.holdRegistration(info.snapshotID)()
		}
		s.imports.end(conn, info.snapshotID, res.GetCommandId())
	}
	handled, err := s.settleSandboxCommand(ctx, conn, res, info, outcome)
	if outcome == takeUnknown {
		switch {
		case err != nil:
			log.WarnContext(ctx, "pending_sandbox_command_result_apply_failed", slog.Any("error", err))
		case handled:
			log.InfoContext(ctx, "pending_sandbox_command_result_received")
		default:
			log.InfoContext(ctx, "agent_command_result_unknown")
		}
		return
	}
	code := "ok"
	if res.GetError() != nil {
		code = res.GetError().GetCode().String()
	}
	log.InfoContext(ctx, "agent_command_result", slog.String("command", info.kind.String()), slog.String("result", code),
		slog.String("sandbox_id", info.sandboxID), slog.String("snapshot_id", info.snapshotID))
	switch info.kind {
	case cmdCreateSandbox:
		if res.GetError().GetCode() == ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
			// A competing end owns teardown. Apply its state through the
			// sandbox updates or the next state report.
			break
		}
		if res.GetError() != nil {
			// A transient database error is retried inside
			// Timing.CreateFailTimeout; a failure that remains closes this
			// channel while it is current, so the replacement channel's
			// state report settles the CREATING sandbox.
			var attempts int
			var channelClosed bool
			attempts, channelClosed, err = s.failUnsentCreate(ctx, conn, "create_fail_transition_retry",
				[]any{slog.String("sandbox_id", info.sandboxID), slog.String("channel_id", conn.ID)},
				func(dbCtx context.Context) error { return s.failCreateRejected(dbCtx, info.sandboxID) })
			if err != nil {
				log.ErrorContext(ctx, "create_fail_transition_failed", slog.String("sandbox_id", info.sandboxID), slog.String("reason", "agent_rejected"),
					slog.Int("attempts", attempts), slog.Bool("channel_closed", channelClosed), slog.Any("error", err))
			}
			s.watch.fire(info.sandboxID)
		} else if e := res.GetCreateSandbox().GetSandbox(); e != nil {
			err = s.applyResultEntry(ctx, conn, e)
		}
	case cmdDeleteSandbox, cmdPauseSandbox, cmdResumeSandbox:
		if e := res.GetSandbox().GetSandbox(); err == nil && !handled && res.GetError() == nil && e != nil {
			err = s.applyResultEntry(ctx, conn, e)
		}
	case cmdCreateSnapshot:
		err = s.applySnapshotResult(ctx, conn, info, res)
	case cmdExportSnapshot:
		err = s.applyExportResultWithRetry(ctx, conn, info, res)
	case cmdImportSnapshot:
		if res.GetError() == nil {
			err = s.applyImportResult(ctx, conn, info, res, log)
		}
	case cmdWithdrawUpdate:
		if res.GetError() == nil && info.updateOfferID != "" {
			// An acknowledgement from either channel must leave any newer offer intact.
			// The server removed the command record before it applied the result and
			// the agent answers once, so a transient database error would leave the
			// stale offer that a later channel withdraws again. Retry with the guard
			// `update_offer_id = $2`: a retry after an unknown commit outcome or after
			// a newer offer clears nothing more. A failure that remains closes this
			// channel while it is current, so the replacement channel evaluates the
			// device again and withdraws the offer that is still recorded.
			err = s.applyResultWithRetry(ctx, conn, resultApplyEvents{
				retry:     "withdraw_offer_clear_retry",
				recovered: "withdraw_offer_clear_recovered",
				abandoned: "withdraw_offer_clear_abandoned",
			}, errWithdrawOfferNotCleared, []any{slog.String("device_id", conn.DeviceID), slog.String("offer_id", info.updateOfferID), slog.String("command_id", res.GetCommandId())},
				func(ctx context.Context) error {
					_, err := s.DB.Pool.Exec(ctx, "UPDATE devices SET update_offer_id = NULL WHERE device_id = $1 AND update_offer_id = $2",
						conn.DeviceID, info.updateOfferID)
					return err
				})
		}
	}
	if err != nil {
		log.WarnContext(ctx, "agent_command_result_apply_failed", slog.Any("error", err))
		// A pause settlement error leaves caller_pause_command_id pending
		// even when the agent rejected the pause, so the waiting caller must
		// see INTERNAL instead of the rejection that was not recorded. A
		// rejected resume changes no sandbox state, so it keeps the agent's
		// status also when its pending ID could not be cleared.
		if info.kind == cmdPauseSandbox || (res.GetError() == nil && info.kind == cmdResumeSandbox) {
			res = &ownsandv1.AgentCommandResult{CommandId: res.GetCommandId(), Error: &ownsandv1.ErrorDetail{
				Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "the control plane could not record the sandbox command result",
			}}
		}
	}
	deliver := func() bool { return s.Hub.Commands.Deliver(res.GetCommandId(), res) }
	if gate := s.commandDeliveryGate.Load(); gate != nil {
		(*gate)(info, deliver)
		return
	}
	deliver()
}

// errWithdrawOfferNotCleared is the cause that closes a channel whose
// successful withdrawal could not clear the recorded update offer.
var errWithdrawOfferNotCleared = errors.New("the update offer of a successful withdrawal could not be cleared")

// applyImportResult records the copy of a successful import result with
// applyResultWithRetry. The server removed the command record before it
// applied the result and the agent sends the result once, so a result that a
// transient database error loses would leave the copy on the device untracked
// by snapshot_copies: a later deletion of the snapshot would not include the
// device. registerImportedCopy is idempotent (the copy row is inserted with
// ON CONFLICT DO NOTHING, and a snapshot that was deleted meanwhile only
// makes the importer get the delete command), so a retry after a commit whose
// outcome is unknown changes nothing more. When the application ends without
// success while conn is still the current channel of its device, the channel
// is closed: the state report of the replacement channel then recovers the
// copy that the agent lists or removes the copy that it does not list. A
// replacement channel that already owns the device is never closed. The
// caller delivers the result to the waiting create after this returns, so the
// create observes the outcome: it sends its create command only on a channel
// that is still open.
func (s *Service) applyImportResult(ctx context.Context, conn *hub.Conn, info commandInfo, res *ownsandv1.AgentCommandResult, log *slog.Logger) error {
	return s.applyResultWithRetry(ctx, conn, resultApplyEvents{
		retry:     "import_result_apply_retry",
		recovered: "import_result_apply_recovered",
		abandoned: "import_result_apply_abandoned",
	}, errImportResultNotApplied, []any{slog.String("snapshot_id", info.snapshotID), slog.String("command_id", res.GetCommandId())},
		func(ctx context.Context) error { return s.registerImportedCopy(ctx, conn, info, log) })
}

// errImportResultNotApplied is the cause that closes a channel whose
// import-snapshot result could not be applied.
var errImportResultNotApplied = errors.New("the import-snapshot result could not be applied")

// registerImportedCopy records the local copy that a successful import
// result reports, and the macOS hardware model of the snapshot, in one
// transaction. The transaction first locks the importing device row FOR UPDATE
// and reads its stored capabilities, and skips the write when the device is
// absent or removed. It then locks the parent snapshot row FOR SHARE, inserts
// the copy row and merges the model of the snapshot into the capabilities.
//
// The agent checks that it supports the model before it downloads the
// snapshot, so a successful import confirms the support, but the agent lists
// the model in its capability report only later. The scheduler treats a
// device that holds the snapshot without the listed model as a permanent
// mismatch, and it evaluates that rule before the lineage reservation (a
// transient condition). The copy row and the model therefore commit together:
// a create takes the device row FOR UPDATE before it reads the capabilities
// and the copy list (placementDevices, refreshPlacement), so it sees both
// changes or neither, never the copy without the model. The next capability
// report of the agent replaces the stored value, so an agent that no longer
// lists the model withdraws it. The merge is idempotent, so the result
// application retry may repeat it. A snapshot without a model (not a macOS
// snapshot) changes no capabilities, and a device without stored capabilities
// stays without them: the scheduler treats that device as not reported yet.
//
// The device lock is FOR UPDATE from the start and never upgraded from FOR
// SHARE: two results of one device that both held FOR SHARE would deadlock on
// the upgrade, while two FOR UPDATE locks serialize. The lock is the one that
// the state report and the removal take.
//
// The device lock keeps a copy row from outliving a removal: the removal
// holds the device row FOR UPDATE before it deletes the snapshot_copies rows
// of the device, and snapshot_copies has no foreign key on device_id, so
// without the lock an insert that commits after that delete would leave a row
// for a removed device that a later snapshot deletion would then list as a
// holder. A result that waits for an in-flight removal finds the removed
// state once the removal commits and writes nothing. No delete_snapshot is
// sent in that case: the removal already deleted the copy rows and closes the
// channel, and the agent's data for the device is the removal's concern. The
// device row comes before the snapshot row, the order of the removal (device
// FOR UPDATE, then snapshot rows FOR UPDATE), so the two cannot deadlock. The
// organization row is not locked: the device row already serializes with the
// removal.
//
// The snapshot lock conflicts with the FOR UPDATE lock that every snapshot
// deletion takes before it lists the holders of the snapshot, so the two
// orders are consistent: when the result commits first, the deletion reads
// the copy row and includes the importer in its fanout, and when the
// deletion commits first, the snapshot is absent here, no row is written and
// the importer is sent the delete command itself, because the deletion's
// fanout could not know a device that had not reported its copy yet. The
// command is sent after the transaction ended, so no database lock is held
// while the channel is written.
func (s *Service) registerImportedCopy(ctx context.Context, conn *hub.Conn, info commandInfo, log *slog.Logger) error {
	present := false
	deviceActive := true
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		present, deviceActive = false, true
		var state int16
		var caps []byte
		err := tx.QueryRow(ctx, "SELECT state, capabilities FROM devices WHERE device_id = $1 FOR UPDATE", conn.DeviceID).Scan(&state, &caps)
		if errors.Is(err, pgx.ErrNoRows) {
			deviceActive = false
			return nil
		}
		if err != nil {
			return err
		}
		if ownsandv1.DeviceState(state) == ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
			deviceActive = false
			return nil
		}
		var one int
		var model []byte
		err = tx.QueryRow(ctx, "SELECT 1, COALESCE(macos_hardware_model, ''::bytea) FROM snapshots WHERE snapshot_id = $1 FOR SHARE", info.snapshotID).Scan(&one, &model)
		if errors.Is(err, pgx.ErrNoRows) {
			present = false
			return nil
		}
		if err != nil {
			return err
		}
		present = true
		if _, err = tx.Exec(ctx, "INSERT INTO snapshot_copies (snapshot_id, device_id) VALUES ($1, $2) ON CONFLICT DO NOTHING", info.snapshotID, conn.DeviceID); err != nil {
			return err
		}
		if len(model) == 0 || len(caps) == 0 {
			return nil
		}
		return s.mergeMacOSModelTx(ctx, tx, conn.DeviceID, caps, model)
	})
	if err != nil {
		return err
	}
	if !deviceActive {
		log.InfoContext(ctx, "snapshot_import_result_device_removed", slog.String("snapshot_id", info.snapshotID))
		return nil
	}
	if !present {
		log.InfoContext(ctx, "snapshot_import_result_late", slog.String("snapshot_id", info.snapshotID))
		s.sendDeleteSnapshot(ctx, conn, info.orgID, info.snapshotID)
	}
	return nil
}

func (s *Service) applyResultEntry(ctx context.Context, conn *hub.Conn, e *ownsandv1.SandboxStateEntry) error {
	res, err := s.applySandboxUpdate(ctx, conn.DeviceID, e, sandboxEntryFromCommandResult)
	if err != nil {
		return err
	}
	if res.applied {
		// Watchers are keyed by the lowercase canonical ID, so an agent's
		// uppercase spelling must not skip them.
		s.watch.fire(canonicalUUID(e.GetSandboxId()))
	}
	if res.delete != nil {
		s.sendDelete(ctx, conn, conn.OrganizationID, *res.delete)
	}
	return nil
}
