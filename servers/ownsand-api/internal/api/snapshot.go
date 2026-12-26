// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/internal/backoff"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// SnapshotHandler serves SnapshotService.
type SnapshotHandler struct{ *Service }

var _ ownsandv1connect.SnapshotServiceHandler = SnapshotHandler{}

// maxSnapshotParts bounds the part numbers of one export.
const maxSnapshotParts = 10000

const snapshotColumns = `snapshot_id::text, organization_id::text, source_sandbox_id::text, COALESCE(device_id::text, ''), state, export_state,
	guest_os, host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode, has_memory_state, size_bytes, COALESCE(macos_hardware_model, ''::bytea),
	COALESCE(machine_lineage::text, ''), created_by_kind, created_by_id, create_time,
	COALESCE(export_command_id::text, ''), COALESCE(export_channel_id::text, ''), COALESCE(export_device_id::text, '')`

type snapshotRow struct {
	pb      *ownsandv1.Snapshot
	lineage string
	// exportCommandID is the command ID of the latest export attempt; it is
	// also the attempt ID in the part keys. It is empty for snapshots that
	// predate attempt IDs or were never exported.
	exportCommandID string
	// exportChannelID is the ID of the agent channel that received the
	// command of the latest export attempt.
	exportChannelID string
	// exportDeviceID is the device whose agent channel exportChannelID is:
	// the device that runs the latest export attempt. It differs from the
	// original device (pb.DeviceId) when the attempt runs on an imported
	// copy. It is empty for rows that no attempt named an owner device for.
	exportDeviceID string
}

// exportOwnerDevice returns the device that owns the latest export attempt.
// Rows without a stored owner device (migration 0024 leaves the column NULL
// for them) were exported by the device that held the original.
func (sn *snapshotRow) exportOwnerDevice() string {
	if sn.exportDeviceID != "" {
		return sn.exportDeviceID
	}
	return sn.pb.GetDeviceId()
}

func scanSnapshot(row pgx.Row, extraDest ...any) (*snapshotRow, error) {
	var sn ownsandv1.Snapshot
	var state, export, guest, host, arch, network, kind int16
	var createdBy, lineage, exportCommand, exportChannel, exportDevice string
	var created time.Time
	var res ownsandv1.Resources
	dest := []any{&sn.SnapshotId, &sn.OrganizationId, &sn.SourceSandboxId, &sn.DeviceId, &state, &export, &guest, &host, &arch,
		&res.VcpuCount, &res.MemoryMib, &res.DiskGib, &network, &sn.HasMemoryState, &sn.SizeBytes, &sn.MacosHardwareModel, &lineage,
		&kind, &createdBy, &created, &exportCommand, &exportChannel, &exportDevice}
	if err := row.Scan(append(dest, extraDest...)...); err != nil {
		return nil, err
	}
	sn.State = ownsandv1.SnapshotState(state)
	sn.ExportState = ownsandv1.SnapshotExportState(export)
	sn.GuestOs = ownsandv1.GuestOs(guest)
	sn.HostOs = ownsandv1.HostOs(host)
	sn.Arch = ownsandv1.Arch(arch)
	sn.Resources = &res
	sn.NetworkMode = ownsandv1.NetworkMode(network)
	sn.CreatedBy = principalProto(kind, createdBy)
	sn.CreateTime = ts(created)
	if len(sn.MacosHardwareModel) == 0 {
		sn.MacosHardwareModel = nil
	}
	return &snapshotRow{pb: &sn, lineage: lineage, exportCommandID: exportCommand, exportChannelID: exportChannel, exportDeviceID: exportDevice}, nil
}

func loadSnapshot(ctx context.Context, q db.Querier, orgID, snapshotID string, lock bool) (*snapshotRow, error) {
	if lock {
		return loadSnapshotLocked(ctx, q, orgID, snapshotID, " FOR UPDATE")
	}
	return loadSnapshotLocked(ctx, q, orgID, snapshotID, "")
}

// loadSnapshotShared loads a snapshot row with FOR SHARE: the row cannot be
// deleted or updated until the transaction ends, while other FOR SHARE
// readers proceed.
func loadSnapshotShared(ctx context.Context, q db.Querier, orgID, snapshotID string) (*snapshotRow, error) {
	return loadSnapshotLocked(ctx, q, orgID, snapshotID, " FOR SHARE")
}

func loadSnapshotLocked(ctx context.Context, q db.Querier, orgID, snapshotID, lockClause string) (*snapshotRow, error) {
	sql := "SELECT " + snapshotColumns + " FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2" + lockClause
	sn, err := scanSnapshot(q.QueryRow(ctx, sql, orgID, snapshotID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound("snapshot")
	}
	return sn, err
}

// stateErr applies the sandbox state rule of a table row: unavailable for
// UNREACHABLE and failed_precondition for the other states.
func stateErr(state ownsandv1.SandboxState, rpc string) error {
	if state == ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE {
		return errUnavailable("the sandbox's device is offline")
	}
	return errPrecondition(fmt.Sprintf("%s is not allowed in state %s", rpc, state))
}

// snapshotFailTimeout bounds the database update that ends a snapshot or
// export attempt whose command could not be queued. The request context
// cannot be used for it because its end is a common cause of the failure.
const snapshotFailTimeout = 5 * time.Second

func (h SnapshotHandler) CreateSnapshot(ctx context.Context, req *connect.Request[ownsandv1.CreateSnapshotRequest]) (*connect.Response[ownsandv1.CreateSnapshotResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	p, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes)
	if err != nil {
		return nil, err
	}
	if err := h.checkBilling(ctx, h.DB.Pool, orgID, restrictWhenBlocked); err != nil {
		return nil, err
	}
	sandboxID, err := normalizeID("sandbox_id", req.Msg.GetSandboxId())
	if err != nil {
		return nil, err
	}
	var snap *snapshotRow
	var conn *hub.Conn
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Lock the organization row before the sandbox row, as
		// DeleteOrganization does: the snapshot insert takes FOR KEY SHARE
		// on it through its foreign key.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		sb, err := loadSandbox(ctx, tx, orgID, sandboxID, true)
		if err != nil {
			return err
		}
		state, _ := sb.shownState()
		if state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING && state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			return stateErr(state, "CreateSnapshot")
		}
		conn = h.Hub.Live(sb.DeviceID)
		if conn == nil {
			return errUnavailable("the sandbox's device has no live agent channel")
		}
		id := newID()
		lineage := any(nil)
		if sb.GuestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
			lineage = sb.ID
			if sb.MachineLineage != "" {
				lineage = sb.MachineLineage
			}
		}
		snap, err = scanSnapshot(tx.QueryRow(ctx, `INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id, device_id, state, export_state,
			guest_os, host_os, arch, vcpu_count, memory_mib, disk_gib, network_mode, machine_lineage, created_by_kind, created_by_id, create_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) RETURNING `+snapshotColumns,
			id, orgID, sb.ID, sb.DeviceID, int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING), int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_NOT_EXPORTED),
			int16(sb.GuestOS), int16(sb.HostOS), int16(sb.Arch), sb.VCPUCount, sb.MemoryMiB, sb.DiskGiB, int16(sb.NetworkMode), lineage, int16(p.Kind), p.ID, h.now()))
		return err
	})
	if err != nil {
		// A returned snapshot means the INSERT callback succeeded and the
		// error came from COMMIT. Recover before returning the original error.
		if snap != nil && db.IsCommitOutcomeUnknown(err) {
			h.recoverSnapshotCreateCommit(ctx, conn, orgID, sandboxID, snap.pb.GetSnapshotId(), err)
		}
		return nil, h.internal(ctx, "create snapshot", err)
	}
	if _, err := h.sendCommand(ctx, conn, commandInfo{kind: cmdCreateSnapshot, orgID: orgID, sandboxID: snap.pb.GetSourceSandboxId(), snapshotID: snap.pb.GetSnapshotId()},
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CreateSnapshot{CreateSnapshot: &ownsandv1.CreateSnapshotCommand{
			SnapshotId: snap.pb.GetSnapshotId(), SandboxId: snap.pb.GetSourceSandboxId(),
		}}}); err != nil {
		// The send failed before the command was queued, often because the
		// request context ended, so the failure transition must not use it.
		// It acts only while the record is still CREATING, so it never
		// overwrites a state that another writer set. A transient database
		// error is retried inside Timing.CreateFailTimeout; a failure that
		// remains closes conn while it is the current channel, so that the
		// state report of the replacement channel settles the CREATING
		// record. The response stays unavailable either way.
		var applied bool
		attempts, channelClosed, execErr := h.failUnsentCreate(ctx, conn, "snapshot_create_fail_transition_retry",
			[]any{slog.String("snapshot_id", snap.pb.GetSnapshotId()), slog.String("channel_id", conn.ID)},
			func(dbCtx context.Context) error {
				tag, err := h.DB.Pool.Exec(dbCtx, "UPDATE snapshots SET state = $2 WHERE snapshot_id = $1 AND state = $3", snap.pb.GetSnapshotId(),
					int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED), int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING))
				applied = err == nil && tag.RowsAffected() > 0
				return err
			})
		attrs := []any{slog.String("snapshot_id", snap.pb.GetSnapshotId()), slog.String("channel_id", conn.ID), slog.Any("send_error", err),
			slog.Bool("applied", applied), slog.Int("attempts", attempts)}
		if execErr != nil {
			h.Logger.ErrorContext(ctx, "snapshot_create_fail_transition_failed", append(attrs, slog.Bool("channel_closed", channelClosed), slog.Any("error", execErr))...)
		} else {
			h.Logger.WarnContext(ctx, "snapshot_create_send_failed", attrs...)
		}
		return nil, errUnavailable("the agent channel closed")
	}
	return connect.NewResponse(&ownsandv1.CreateSnapshotResponse{Snapshot: snap.pb}), nil
}

// recoverSnapshotCreateCommit settles a possibly committed insert whose
// command was never sent. A missing or already settled record is resolved.
func (s *Service) recoverSnapshotCreateCommit(ctx context.Context, conn *hub.Conn, orgID, sandboxID, snapshotID string, commitErr error) {
	attrs := []any{slog.String("snapshot_id", snapshotID), slog.String("channel_id", conn.ID)}
	var applied bool
	attempts, channelClosed, err := s.failUnsentCreate(ctx, conn, "snapshot_create_fail_transition_retry", attrs, func(dbCtx context.Context) error {
		applied = false
		return s.DB.InTx(dbCtx, func(tx pgx.Tx) error {
			if err := lockOrganizationShare(dbCtx, tx, orgID); err != nil {
				if connect.CodeOf(err) == connect.CodeNotFound {
					return nil // Deleting the organization also deletes its snapshots.
				}
				return err
			}
			// Wait on the same source row as the INSERT transaction. A
			// snapshot lookup could miss that transaction's uncommitted row.
			var locked int
			err := tx.QueryRow(dbCtx, "SELECT 1 FROM sandboxes WHERE organization_id = $1 AND sandbox_id = $2 FOR UPDATE", orgID, sandboxID).Scan(&locked)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			// A snapshot can outlive its source sandbox. This statement gets
			// a fresh read-committed view after the source lock wait.
			tag, err := tx.Exec(dbCtx, "UPDATE snapshots SET state = $3 WHERE organization_id = $1 AND snapshot_id = $2 AND state = $4",
				orgID, snapshotID, int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED), int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING))
			applied = tag.RowsAffected() > 0
			return err
		})
	})
	attrs = append(attrs, slog.Any("commit_error", commitErr), slog.Bool("applied", err == nil && applied),
		slog.Int("attempts", attempts), slog.Bool("channel_closed", channelClosed))
	if err != nil {
		s.Logger.ErrorContext(ctx, "snapshot_create_fail_transition_failed", append(attrs, slog.Any("error", err))...)
	} else {
		s.Logger.WarnContext(ctx, "snapshot_create_commit_failed", attrs...)
	}
}

// applySnapshotResult retries database errors because the agent sends the
// result once and the server already removed the command record. Both writes
// act only on a CREATING row. A successful result for a missing row triggers
// local copy deletion after the transaction commits. If the result stays
// unapplied, the server closes the current channel so the replacement
// channel's state report can reconcile the snapshot.
func (s *Service) applySnapshotResult(ctx context.Context, conn *hub.Conn, info commandInfo, res *ownsandv1.AgentCommandResult) error {
	var missing bool
	err := s.applyResultWithRetry(ctx, conn, resultApplyEvents{
		retry:     "snapshot_result_apply_retry",
		recovered: "snapshot_result_apply_recovered",
		abandoned: "snapshot_result_apply_abandoned",
	}, errSnapshotResultNotApplied, []any{slog.String("snapshot_id", info.snapshotID), slog.String("command_id", res.GetCommandId())},
		func(dbCtx context.Context) error {
			var err error
			missing, err = s.applySnapshotResultOnce(dbCtx, info, res)
			return err
		})
	if err == nil && missing {
		s.Logger.InfoContext(ctx, "snapshot_create_result_late", slog.String("snapshot_id", info.snapshotID),
			slog.String("device_id", conn.DeviceID), slog.String("channel_id", conn.ID), slog.String("command_id", res.GetCommandId()))
		s.sendDeleteSnapshot(ctx, conn, info.orgID, info.snapshotID)
	}
	return err
}

// errSnapshotResultNotApplied is the cause that closes a channel whose
// create-snapshot result could not be applied.
var errSnapshotResultNotApplied = errors.New("the create-snapshot result could not be applied")

// applySnapshotResultOnce reports whether a successful create has no snapshot row.
func (s *Service) applySnapshotResultOnce(ctx context.Context, info commandInfo, res *ownsandv1.AgentCommandResult) (bool, error) {
	entry := res.GetCreateSnapshot().GetSnapshot()
	if res.GetError() != nil || entry == nil {
		_, err := s.DB.Pool.Exec(ctx, "UPDATE snapshots SET state = $2 WHERE snapshot_id = $1 AND state = $3", info.snapshotID,
			int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_FAILED), int16(ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING))
		return false, err
	}
	var missing bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		applied, err := s.applySnapshotEntryTx(ctx, tx, info.snapshotID, entry)
		if err != nil || applied {
			return err
		}
		// The guarded update also skips rows that another writer settled
		// and results with an unrecognized state.
		return tx.QueryRow(ctx, "SELECT NOT EXISTS (SELECT 1 FROM snapshots WHERE snapshot_id = $1)", info.snapshotID).Scan(&missing)
	})
	return missing, err
}

type snapshotExportOutcome struct {
	snapshotID string
	commandID  string
	reason     string
	parts      int
}

// log records the outcome after the transaction that applied it commits.
func (o snapshotExportOutcome) log(ctx context.Context, logger *slog.Logger) {
	if o.reason != "" {
		logger.WarnContext(ctx, "export_failed", slog.String("snapshot_id", o.snapshotID), slog.String("command_id", o.commandID), slog.String("reason", o.reason))
		return
	}
	logger.InfoContext(ctx, "export_completed", slog.String("snapshot_id", o.snapshotID), slog.String("command_id", o.commandID), slog.Int("parts", o.parts))
}

// state is the export state that the transaction of the outcome stored.
func (o snapshotExportOutcome) state() ownsandv1.SnapshotExportState {
	if o.reason != "" {
		return ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED
	}
	return ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED
}

// exportCommitPending carries the outcome of an application attempt whose
// COMMIT reply was lost from one attempt of applyExportResultWithRetry to the
// next. The COMMIT can have succeeded, and the retry then finds the row in
// the terminal state of the same attempt. The retry recognizes that row as
// the result of its own earlier attempt, logs the outcome once and applies
// nothing again, instead of logging the row as stale. A nil outcome means
// that no attempt ended with an unknown commit outcome.
type exportCommitPending struct {
	outcome *snapshotExportOutcome
}

// applyExportResult applies the result of an export command. Only the result
// of the attempt that the snapshot row names (its export command ID) in the
// EXPORTING state changes the row: a result of an earlier attempt that
// arrives late is ignored and leaves the state and the part manifest of the
// current attempt as they are.
//
// When the COMMIT of the application fails with an error that can hide a
// successful commit (db.IsCommitOutcomeUnknown), the outcome of the attempt
// stays in pending. A later call with the same pending that finds the row in
// the terminal state that the outcome set, still owned by the same attempt,
// logs that outcome once and changes nothing. A row of another attempt, in
// another state or deleted keeps the export_result_stale log, and a row that
// is still EXPORTING shows that the commit was rolled back, so the call
// applies the result again. A row that another writer moved to the same
// terminal state of the same attempt before the retry is indistinguishable
// from the lost commit, so the outcome of this result is logged for it; that
// window is limited to the retry delay.
func (s *Service) applyExportResult(ctx context.Context, info commandInfo, commandID string, res *ownsandv1.AgentCommandResult, pending *exportCommitPending) error {
	var outcome *snapshotExportOutcome
	var callbackDone bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var export int16
		var owner string
		err := tx.QueryRow(ctx, "SELECT export_state, COALESCE(export_command_id::text, '') FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", info.snapshotID).Scan(&export, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // deleted meanwhile; its clean-up job removes the parts
		}
		if err != nil {
			return err
		}
		state := ownsandv1.SnapshotExportState(export)
		if p := pending.outcome; p != nil && owner == commandID && state == p.state() {
			// The COMMIT of an earlier attempt succeeded and only its reply
			// was lost. Nothing is applied again, and the outcome is logged
			// once after this read-only transaction commits.
			outcome = p
			callbackDone = true
			return nil
		}
		if state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING || owner != commandID {
			s.Logger.InfoContext(ctx, "export_result_stale", slog.String("snapshot_id", info.snapshotID), slog.String("command_id", commandID),
				slog.String("current_command_id", owner), slog.String("export_state", ownsandv1.SnapshotExportState(export).String()))
			return nil
		}
		// The row is still EXPORTING for this attempt, so an earlier commit of
		// it with an unknown outcome was rolled back.
		pending.outcome = nil
		result := res.GetExportSnapshot()
		reason := ""
		switch {
		case res.GetError() != nil:
			reason = "agent_error_" + res.GetError().GetCode().String()
		case result == nil || len(result.GetParts()) == 0:
			reason = "no_parts"
		default:
			// Reject duplicate part numbers before the manifest insert so a
			// part key conflict cannot abort the failure transition.
			seen := make(map[int32]struct{}, len(result.GetParts()))
			var highest int32
			for _, part := range result.GetParts() {
				if part.GetPartNumber() < 1 || part.GetPartNumber() > maxSnapshotParts || len(part.GetSha256()) != 32 || part.GetSizeBytes() < 0 {
					reason = "invalid_part"
					break
				}
				if _, dup := seen[part.GetPartNumber()]; dup {
					reason = "invalid_part"
					break
				}
				seen[part.GetPartNumber()] = struct{}{}
				highest = max(highest, part.GetPartNumber())
			}
			// The numbers must also form the contiguous set 1..N: a restore
			// reads the manifest in ascending order and the agent rejects
			// an ordered list that does not start at 1 and rise by one, so
			// a snapshot with a gap or a first number above 1 could never
			// be imported. Every number is unique and within 1..10000
			// here, so the set is exactly 1..N when the highest number
			// equals the part count. The order of the reported parts does
			// not matter.
			if reason == "" && int(highest) != len(result.GetParts()) {
				reason = "invalid_part"
			}
		}
		if reason != "" {
			outcome, err = s.failExportTx(ctx, tx, info.orgID, info.snapshotID, commandID, reason)
			callbackDone = err == nil
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM snapshot_parts WHERE snapshot_id = $1", info.snapshotID); err != nil {
			return err
		}
		parts := result.GetParts()
		numbers := make([]int32, len(parts))
		sizes := make([]int64, len(parts))
		hashes := make([][]byte, len(parts))
		for i, part := range parts {
			numbers[i], sizes[i], hashes[i] = part.GetPartNumber(), part.GetSizeBytes(), part.GetSha256()
		}
		if _, err := tx.Exec(ctx, `INSERT INTO snapshot_parts (snapshot_id, part_number, size_bytes, sha256)
			SELECT $1, part_number, size_bytes, sha256
			FROM unnest($2::integer[], $3::bigint[], $4::bytea[]) AS parts(part_number, size_bytes, sha256)`,
			info.snapshotID, numbers, sizes, hashes); err != nil {
			return err
		}
		// The snapshot is importable and billed from the reported sizes at
		// once; the export verifier checks them against R2 after the upload
		// URLs of the attempt expired (see export_verify.go).
		if _, err := tx.Exec(ctx, "UPDATE snapshots SET export_state = $2, export_verified = false, export_verify_after = $3 WHERE snapshot_id = $1",
			info.snapshotID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED), s.now().Add(s.exportVerifyDelay())); err != nil {
			return err
		}
		outcome = &snapshotExportOutcome{snapshotID: info.snapshotID, commandID: commandID, parts: len(parts)}
		callbackDone = true
		return nil
	})
	if err != nil {
		if callbackDone && outcome != nil && db.IsCommitOutcomeUnknown(err) {
			// The COMMIT reply can be lost after PostgreSQL committed the
			// result. The caller retries on a transient error, and the retry
			// resolves the outcome from the stored row (see above).
			pending.outcome = outcome
		}
		return err
	}
	pending.outcome = nil
	if outcome != nil {
		outcome.log(ctx, s.Logger)
	}
	return nil
}

// Retry of the application of an export result after a transient database
// error.
const (
	// DefaultExportApplyRetryWindow bounds the retry of an export result.
	DefaultExportApplyRetryWindow = 15 * time.Second
	// DefaultExportApplyRetryBackoff is the initial backoff step before jitter.
	DefaultExportApplyRetryBackoff = 250 * time.Millisecond
	// exportApplyRetryBackoffMax caps the doubling wait between attempts.
	exportApplyRetryBackoffMax = 2 * time.Second
)

// errExportResultNotApplied is the cause that closes a channel whose export
// result could not be applied before the retry window ended.
var errExportResultNotApplied = errors.New("the export result could not be applied")

func (s *Service) exportApplyRetryWindow() time.Duration {
	if s.Timing.ExportApplyRetryWindow > 0 {
		return s.Timing.ExportApplyRetryWindow
	}
	return DefaultExportApplyRetryWindow
}

func (s *Service) exportFailTimeout() time.Duration {
	if s.Timing.ExportFailTimeout > 0 {
		return s.Timing.ExportFailTimeout
	}
	return snapshotFailTimeout
}

func (s *Service) exportApplyRetryBackoff() time.Duration {
	if s.Timing.ExportApplyRetryBackoff > 0 {
		return s.Timing.ExportApplyRetryBackoff
	}
	return DefaultExportApplyRetryBackoff
}

// applyExportResultWithRetry applies an export result with
// applyResultWithRetry. The server removed the command record before it
// applied the result, and the row stays EXPORTING with a live owner channel,
// which neither a repeat ExportSnapshot nor the owner's state report would
// release, so a result that is lost here would strand the export. Every
// attempt reruns the snapshot row lock and the command ID check of
// applyExportResult, so a retry after a commit whose outcome is unknown,
// after a newer attempt or after the deletion of the snapshot changes
// nothing more. A transient database error is retried until the window
// ends. A permanent error is not retried but ends the application the same
// way (the export_result_apply_abandoned log): while conn is still the
// current channel of its device, the channel is closed, so the state report
// of the replacement channel fails the abandoned attempt with a clean-up job
// and an explicit retry of the export sends a new command.
func (s *Service) applyExportResultWithRetry(ctx context.Context, conn *hub.Conn, info commandInfo, res *ownsandv1.AgentCommandResult) error {
	commandID := res.GetCommandId()
	var pending exportCommitPending
	return s.applyResultWithRetry(ctx, conn, resultApplyEvents{
		retry:     "export_result_apply_retry",
		recovered: "export_result_apply_recovered",
		abandoned: "export_result_apply_abandoned",
	}, errExportResultNotApplied, []any{slog.String("snapshot_id", info.snapshotID), slog.String("command_id", commandID)},
		func(ctx context.Context) error { return s.applyExportResult(ctx, info, commandID, res, &pending) })
}

// errExportClaimNotReleased is the cause that closes a channel whose unsent
// export attempt could not be marked EXPORT_FAILED.
var errExportClaimNotReleased = errors.New("the export claim of an unsent command could not be released")

type unsentExportReason string

const (
	exportClaimCommitFailed unsentExportReason = "claim_commit_failed"
	exportSendFailed        unsentExportReason = "send_failed"
)

// failUnsentExport ends an attempt whose command was never queued, after
// either a claim commit error or a command send failure. It sets
// EXPORT_FAILED while the row still names the attempt and is EXPORTING, so a
// concurrent retry that owns the row by now keeps its state; zero affected
// rows (a newer attempt, a deleted or an already settled snapshot) count as
// resolved. The update uses a bounded context that does not depend on the
// request context, because a canceled request is a common cause of the send
// failure, and retries after a transient database error (see
// isTransientDBError) with the jittered exponential backoff of the export result
// application until Timing.ExportFailTimeout ends. No clean-up job is
// recorded because the agent never received the command, so no upload URL
// exists for the attempt.
//
// A permanent error or the end of the budget leaves the row EXPORTING and
// owned by conn, which neither a repeat ExportSnapshot nor the owner's state
// report would release while conn is live. The helper then closes conn, but
// only while it is still the current channel of its device, so the state
// report of the replacement channel fails the abandoned attempt (the
// owner_channel_replaced rule of the reconciliation) and a replacement
// channel that is already current is never closed. The caller keeps the
// original RPC error.
func (s *Service) failUnsentExport(ctx context.Context, conn *hub.Conn, orgID, snapshotID, commandID string, reason unsentExportReason, cause slog.Attr) {
	// Keep the context's values but not its cancellation.
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.exportFailTimeout())
	defer cancel()
	b := backoff.Backoff{Min: s.exportApplyRetryBackoff(), Max: exportApplyRetryBackoffMax}
	for attempt := 1; ; attempt++ {
		applied, err := s.releaseUnsentExport(dbCtx, orgID, snapshotID, commandID, reason)
		if err == nil {
			s.Logger.WarnContext(dbCtx, "export_failed", slog.String("snapshot_id", snapshotID), slog.String("command_id", commandID), slog.String("channel_id", conn.ID),
				slog.String("reason", string(reason)), cause, slog.Bool("applied", applied), slog.Int("attempts", attempt))
			return
		}
		if isTransientDBError(err) && dbCtx.Err() == nil {
			delay := b.Next()
			s.Logger.WarnContext(dbCtx, "export_fail_transition_retry", slog.String("snapshot_id", snapshotID), slog.String("command_id", commandID),
				slog.String("channel_id", conn.ID), slog.Int("attempt", attempt), slog.Duration("backoff", delay), slog.Any("error", err))
			// Run the final update even if the budget ends during the wait.
			_ = backoff.Sleep(dbCtx, delay)
			continue
		}
		// Check ownership and close under one hub lock. A separate lookup
		// followed by conn.Close could close a replacement channel that
		// registers between the two steps and log a stale flag.
		channelClosed := s.Hub.CloseIfCurrent(conn, errExportClaimNotReleased)
		s.Logger.ErrorContext(dbCtx, "export_fail_transition_failed", slog.String("snapshot_id", snapshotID), slog.String("command_id", commandID), slog.String("channel_id", conn.ID),
			slog.String("reason", string(reason)), cause, slog.Bool("applied", false), slog.Int("attempts", attempt),
			slog.Bool("channel_closed", channelClosed), slog.Any("error", err))
		return
	}
}

func (s *Service) releaseUnsentExport(ctx context.Context, orgID, snapshotID, commandID string, reason unsentExportReason) (bool, error) {
	var applied bool
	mark := func(q db.Querier) error {
		// The export fail fault fixture matches this query's predicate.
		tag, err := q.Exec(ctx, "UPDATE snapshots SET export_state = $3 WHERE snapshot_id = $1 AND export_command_id = $2 AND export_state = $4",
			snapshotID, commandID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED), int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING))
		applied = tag.RowsAffected() > 0
		return err
	}
	if reason == exportSendFailed {
		err := mark(s.DB.Pool)
		return applied, err
	}
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Lock by identity first. An attempt predicate in the locking
		// statement could miss the old row version without waiting for
		// the original claim transaction to settle.
		var exists int
		err := tx.QueryRow(ctx, "SELECT 1 FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 FOR UPDATE", orgID, snapshotID).Scan(&exists)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return mark(tx)
	})
	return applied, err
}

// failExportTx sets the EXPORTING snapshot snapshotID to EXPORT_FAILED and
// records a clean-up job for the objects that the attempt attemptID may have
// uploaded. The caller holds
// the snapshot row with FOR UPDATE, so the job's final_sweep_after is
// computed after the last upload URL of the attempt was signed: the attempt
// can sign no more URL once the row is not EXPORTING. The failed attempt's
// objects never outlive the sweep, and a retry writes to the prefix of its
// own attempt. An export that started before migration 0004 has no attempt
// ID and wrote to the legacy parts/ prefix, so the job sweeps that prefix
// (exportedPartsPrefix) and never the malformed attempts// prefix. The caller
// logs the returned outcome after commit.
func (s *Service) failExportTx(ctx context.Context, tx pgx.Tx, orgID, snapshotID, attemptID, reason string) (*snapshotExportOutcome, error) {
	if _, err := tx.Exec(ctx, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1", snapshotID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)); err != nil {
		return nil, err
	}
	if err := s.startCleanupJobTx(ctx, tx, orgID, exportedPartsPrefix(orgID, snapshotID, attemptID)); err != nil {
		return nil, err
	}
	return &snapshotExportOutcome{snapshotID: snapshotID, commandID: attemptID, reason: reason}, nil
}

// attemptPrefix is the R2 key prefix of the objects of one export attempt.
func attemptPrefix(orgID, snapshotID, attemptID string) string {
	return snapshotPrefix(orgID, snapshotID) + "attempts/" + attemptID + "/"
}

// exportedPartsPrefix is the R2 prefix of the parts of an EXPORTED snapshot.
// Migration 0004 kept the command ID NULL for exports in the original layout.
func exportedPartsPrefix(orgID, snapshotID, commandID string) string {
	if commandID == "" {
		return snapshotPrefix(orgID, snapshotID) + "parts/"
	}
	return attemptPrefix(orgID, snapshotID, commandID)
}

func partKey(prefix string, part int32) string {
	return fmt.Sprintf("%s%d", prefix, part)
}

// handleSignedURLRequest issues fresh part URLs to the agent that runs an
// export (UPLOAD, the channel that owns the export attempt of the snapshot
// while it is EXPORTING; the URLs address the objects of that attempt only)
// or an import (DOWNLOAD, the channel to which the server assigned the
// import command of the snapshot, on a device of the organization with the
// same OS and architecture while the snapshot is EXPORTED, for as long as
// finishSnapshotImport waits for the import). URLs expire after 15 minutes and
// are never logged; every denied request, before or inside the transaction, is
// logged once as signed_url_denied.
//
// The eligibility check and the signing run in one transaction that holds
// the snapshot row with FOR SHARE, so snapshot and organization deletion
// (whose row DELETE conflicts with that lock) wait for the signer and
// record their clean-up job afterwards: every URL expires at or before the
// job's final_sweep_after, and a request that loses the race finds no row
// and gets no URL. The transaction ends before the grant is written to the
// agent channel, so a slow channel never holds the lock. The lock order is
// the snapshot row only: the signer takes no device or organization row
// lock.
func (s *Service) handleSignedURLRequest(ctx context.Context, conn *hub.Conn, r *ownsandv1.SignedUrlRequest) error {
	grant := &ownsandv1.SignedUrlGrant{RequestId: r.GetRequestId(), SnapshotId: r.GetSnapshotId(), Operation: r.GetOperation()}
	envelope := &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlGrant{SignedUrlGrant: grant}}
	send := func() error { return conn.Send(ctx, envelope) }
	// deny is the one path of every refusal, early or in the transaction: it
	// logs exactly one signed_url_denied and sends the error grant. The reason
	// is a fixed message. A snapshot ID that fails validation is raw client
	// input, so it is logged as empty; no URL or credential is logged.
	deny := func(code ownsandv1.ErrorCode, msg string) error {
		loggedSnapshotID := r.GetSnapshotId()
		if !validID(loggedSnapshotID) {
			loggedSnapshotID = ""
		}
		s.Logger.WarnContext(ctx, "signed_url_denied", slog.String("device_id", conn.DeviceID), slog.String("snapshot_id", loggedSnapshotID),
			slog.String("channel_id", conn.ID), slog.String("operation", r.GetOperation().String()), slog.String("reason", msg))
		grant.Error = &ownsandv1.ErrorDetail{Code: code, Message: msg}
		grant.PartUrls = nil
		return send()
	}
	if s.Objects == nil {
		return deny(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot export storage is not configured")
	}
	if !validID(r.GetSnapshotId()) || len(r.GetPartNumbers()) == 0 || len(r.GetPartNumbers()) > maxSnapshotParts {
		return deny(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "invalid signed URL request")
	}
	// denied carries a refusal out of the transaction, which ends before the
	// grant is sent.
	var denied *ownsandv1.ErrorDetail
	refuse := func(code ownsandv1.ErrorCode, msg string) error {
		denied = &ownsandv1.ErrorDetail{Code: code, Message: msg}
		return nil
	}
	// importSnapshotID is the snapshot whose assigned import authorized a
	// DOWNLOAD grant; the send checks the assignment again with it.
	var importSnapshotID string
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		sn, err := loadSnapshotShared(ctx, tx, conn.OrganizationID, r.GetSnapshotId())
		if err != nil {
			if connect.CodeOf(err) == connect.CodeNotFound {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "snapshot not found")
			}
			return err
		}
		var host, arch int16
		if err := tx.QueryRow(ctx, "SELECT host_os, arch FROM devices WHERE device_id = $1", conn.DeviceID).Scan(&host, &arch); err != nil {
			return err
		}
		var presign func(string, time.Duration) (string, time.Time, error)
		var prefix string
		switch r.GetOperation() {
		case ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_UPLOAD:
			// The owner is the channel that received the command of the
			// attempt: a channel that replaced it gets no URL. The owner
			// device is the one that runs the attempt, which is not the
			// original device when an imported copy runs the export.
			if sn.pb.GetExportState() != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING || sn.exportOwnerDevice() != conn.DeviceID ||
				sn.exportChannelID != conn.ID {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "the snapshot is not being exported by this channel")
			}
			presign = s.Objects.PresignPut
			prefix = attemptPrefix(conn.OrganizationID, sn.pb.GetSnapshotId(), sn.exportCommandID)
		case ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD:
			if sn.pb.GetExportState() != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED ||
				ownsandv1.HostOs(host) != sn.pb.GetHostOs() || ownsandv1.Arch(arch) != sn.pb.GetArch() {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "the snapshot is not exported for this device")
			}
			// Compatibility is not an assignment: only the channel that
			// runs the import the server sent gets URLs, so the signer is
			// not called for any other request.
			if !s.imports.assigned(conn, sn.pb.GetSnapshotId()) {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, noAssignedImportReason)
			}
			importSnapshotID = sn.pb.GetSnapshotId()
			presign = s.Objects.PresignGet
			prefix = exportedPartsPrefix(conn.OrganizationID, sn.pb.GetSnapshotId(), sn.exportCommandID)
		default:
			return refuse(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "invalid operation")
		}
		var urls []*ownsandv1.SignedPartUrl
		for _, n := range r.GetPartNumbers() {
			if n < 1 || n > maxSnapshotParts {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "invalid part number")
			}
			u, exp, err := presign(partKey(prefix, n), signedURLLifetime)
			if err != nil {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "signing failed")
			}
			urls = append(urls, &ownsandv1.SignedPartUrl{PartNumber: n, Url: u, ExpireTime: ts(exp)})
		}
		grant.PartUrls = urls
		return nil
	})
	if err != nil {
		return err
	}
	if denied != nil {
		return deny(denied.GetCode(), denied.GetMessage())
	}
	// The assignment that the transaction checked can end while the send
	// waits for room in a full outbound queue, which is bounded by the
	// queue-full wait and not by the import wait. A DOWNLOAD grant therefore
	// checks the assignment again at the moment it is queued, and an expired
	// assignment gets the same denial as a request that arrives after the
	// expiry. An UPLOAD grant needs no such check here.
	if r.GetOperation() == ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD {
		err := conn.SendIf(ctx, envelope, func() bool { return s.imports.assigned(conn, importSnapshotID) })
		if errors.Is(err, hub.ErrSendRefused) {
			return deny(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, noAssignedImportReason)
		}
		if err != nil {
			return err
		}
	} else if err := send(); err != nil {
		return err
	}
	s.Logger.InfoContext(ctx, "signed_urls_issued", slog.String("device_id", conn.DeviceID), slog.String("snapshot_id", grant.GetSnapshotId()),
		slog.String("operation", r.GetOperation().String()), slog.Int("parts", len(grant.PartUrls)))
	return nil
}

// noAssignedImportReason is the fixed reason of a DOWNLOAD request without an
// assigned import, whether the request arrives without one or the assignment
// ends before the grant is queued.
const noAssignedImportReason = "no import of the snapshot is assigned to this channel"

func validID(id string) bool { return validateID("id", id) == nil }

func (h SnapshotHandler) GetSnapshot(ctx context.Context, req *connect.Request[ownsandv1.GetSnapshotRequest]) (*connect.Response[ownsandv1.GetSnapshotResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	snapshotID, err := normalizeID("snapshot_id", req.Msg.GetSnapshotId())
	if err != nil {
		return nil, err
	}
	sn, err := loadSnapshot(ctx, h.DB.Pool, orgID, snapshotID, false)
	if err != nil {
		return nil, h.internal(ctx, "get snapshot", err)
	}
	return connect.NewResponse(&ownsandv1.GetSnapshotResponse{Snapshot: sn.pb}), nil
}

func (h SnapshotHandler) ListSnapshots(ctx context.Context, req *connect.Request[ownsandv1.ListSnapshotsRequest]) (*connect.Response[ownsandv1.ListSnapshotsResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	where := []string{"organization_id = $1", "snapshot_id > $2"}
	args := []any{orgID, afterKey(after)}
	if req.Msg.SandboxId != nil {
		sandboxID, err := normalizeID("sandbox_id", req.Msg.GetSandboxId())
		if err != nil {
			return nil, err
		}
		args = append(args, sandboxID)
		where = append(where, fmt.Sprintf("source_sandbox_id = $%d", len(args)))
	}
	if req.Msg.DeviceId != nil {
		deviceID, err := normalizeID("device_id", req.Msg.GetDeviceId())
		if err != nil {
			return nil, err
		}
		args = append(args, deviceID)
		where = append(where, fmt.Sprintf("device_id = $%d", len(args)))
	}
	args = append(args, limit)
	rows, err := h.DB.Pool.Query(ctx, "SELECT "+snapshotColumns+" FROM snapshots WHERE "+strings.Join(where, " AND ")+fmt.Sprintf(" ORDER BY snapshot_id LIMIT $%d", len(args)), args...)
	if err != nil {
		return nil, h.internal(ctx, "list snapshots", err)
	}
	resp := &ownsandv1.ListSnapshotsResponse{}
	resp.Snapshots, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.Snapshot, error) {
		sn, err := scanSnapshot(row)
		if err != nil {
			return nil, err
		}
		return sn.pb, nil
	})
	if err != nil {
		return nil, h.internal(ctx, "list snapshots", err)
	}
	last := ""
	if n := len(resp.Snapshots); n > 0 {
		last = resp.Snapshots[n-1].GetSnapshotId()
	}
	resp.NextPageToken = nextPageToken(len(resp.Snapshots), limit, last)
	return connect.NewResponse(resp), nil
}

func (h SnapshotHandler) DeleteSnapshot(ctx context.Context, req *connect.Request[ownsandv1.DeleteSnapshotRequest]) (*connect.Response[ownsandv1.DeleteSnapshotResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := h.authorize(ctx, tx, orgID, authz.ActionUseSandboxes); err != nil {
			return err
		}
		snapshotID, err := normalizeID("snapshot_id", req.Msg.GetSnapshotId())
		if err != nil {
			return err
		}
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		sn, err := loadSnapshot(ctx, tx, orgID, snapshotID, true)
		if err != nil {
			return err
		}
		var templates bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM templates WHERE snapshot_id = $1)", sn.pb.GetSnapshotId()).Scan(&templates); err != nil {
			return err
		}
		if templates {
			return errPrecondition("a template references the snapshot")
		}
		return h.deleteSnapshotRecordTx(ctx, tx, orgID, sn.pb.GetSnapshotId())
	})
	if err != nil {
		return nil, h.internal(ctx, "delete snapshot", err)
	}
	h.notify()
	return connect.NewResponse(&ownsandv1.DeleteSnapshotResponse{}), nil
}

func (h SnapshotHandler) ExportSnapshot(ctx context.Context, req *connect.Request[ownsandv1.ExportSnapshotRequest]) (*connect.Response[ownsandv1.ExportSnapshotResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	if err := h.checkBilling(ctx, h.DB.Pool, orgID, restrictWhenBlocked); err != nil {
		return nil, err
	}
	snapshotID, err := normalizeID("snapshot_id", req.Msg.GetSnapshotId())
	if err != nil {
		return nil, err
	}
	if h.Objects == nil {
		return nil, errPrecondition("snapshot export storage is not configured")
	}
	var sn *snapshotRow
	var conn *hub.Conn
	var abandoned *snapshotExportOutcome
	claimed := false
	// Every attempt has its own command ID, which the row stores with the
	// ID of the channel that receives the command.
	commandID := newID()
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		sn, err = loadSnapshot(ctx, tx, orgID, snapshotID, true)
		if err != nil {
			return err
		}
		switch sn.pb.GetExportState() {
		case ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED:
			return nil
		case ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING:
			// A healthy export runs on the live channel that owns it, and a
			// repeat call dispatches nothing. Without a live channel the
			// owner cannot be judged and the export stays as it is. A live
			// channel that is not the owner means the export lost its owner
			// without the state report of the new channel having failed it
			// (the channel was replaced while the claim committed): fail the
			// attempt and start a new one. The owner is the device that
			// runs the attempt, which is an imported copy's device when the
			// original is gone.
			live := h.Hub.Live(sn.exportOwnerDevice())
			if live == nil || live.ID == sn.exportChannelID {
				return nil
			}
			abandoned, err = h.failExportTx(ctx, tx, orgID, sn.pb.GetSnapshotId(), sn.exportCommandID, "owner_channel_replaced")
			if err != nil {
				return err
			}
		}
		if sn.pb.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			return errPrecondition("only a ready snapshot can be exported")
		}
		conn, err = h.pickExportOwner(ctx, tx, sn)
		if err != nil {
			return err
		}
		// export_owner_command_id marks the owner as assigned for this attempt.
		// Without it, a trigger resets the owner to the device that holds the
		// original, which is what a claim of a release from before
		// export_device_id needs (migration 0026). The same value as the
		// command ID keeps the owner when the claim re-selects the same device.
		sn, err = scanSnapshot(tx.QueryRow(ctx, `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5, export_device_id = $6, export_owner_command_id = $4
			WHERE snapshot_id = $1 RETURNING `+snapshotColumns,
			sn.pb.GetSnapshotId(), int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING), h.SnapshotPartSizeBytes, commandID, conn.ID, conn.DeviceID))
		claimed = err == nil
		return err
	})
	if err != nil {
		if claimed && !db.CommitRejected(err) {
			// The UPDATE succeeded, but the commit may have lost its reply.
			// Release the claim without dispatching the command. A commit
			// that PostgreSQL confirmed as failed (db.CommitRejected) left
			// the previous export state in place, so there is no claim to
			// release, and the recovery's fallback would close a healthy
			// channel for nothing.
			h.failUnsentExport(ctx, conn, orgID, snapshotID, commandID, exportClaimCommitFailed, slog.Any("commit_error", err))
		}
		return nil, h.internal(ctx, "export snapshot", err)
	}
	if abandoned != nil {
		abandoned.log(ctx, h.Logger)
	}
	if claimed {
		h.Logger.InfoContext(ctx, "export_started", slog.String("snapshot_id", sn.pb.GetSnapshotId()), slog.String("command_id", commandID), slog.String("channel_id", conn.ID))
		if _, err := h.sendCommand(ctx, conn, commandInfo{kind: cmdExportSnapshot, orgID: orgID, snapshotID: sn.pb.GetSnapshotId()},
			&ownsandv1.AgentCommand{CommandId: commandID, Command: &ownsandv1.AgentCommand_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotCommand{
				SnapshotId: sn.pb.GetSnapshotId(), PartSizeBytes: h.SnapshotPartSizeBytes,
			}}}); err != nil {
			// The send failed before the command was queued, often because
			// the request context ended; the helper ends the attempt on a
			// context that does not depend on it.
			h.failUnsentExport(ctx, conn, orgID, snapshotID, commandID, exportSendFailed, slog.Any("send_error", err))
			return nil, errUnavailable("the agent channel closed")
		}
	}
	return connect.NewResponse(&ownsandv1.ExportSnapshotResponse{Snapshot: sn.pb}), nil
}

// pickExportOwner returns the live agent channel that runs a new export
// attempt of sn, whose row the caller holds with FOR UPDATE. The original
// device runs it while it has a live channel. Otherwise an imported copy
// does: the first device (in ID order) that holds a copy row and has a live
// channel. The original is gone after DeviceService.RemoveDevice detached an
// exported snapshot, and a retry of a failed verification must not depend on
// it, because the snapshot stays usable on its copies. A copy row exists
// only for a device that registered a successful import or reported the
// snapshot, and the device removal and the state reports delete it, so a
// copy device is eligible while the row exists and its channel is live. The
// call locks no device row, which keeps the rule that device locks come
// before snapshot locks.
func (h SnapshotHandler) pickExportOwner(ctx context.Context, tx pgx.Tx, sn *snapshotRow) (*hub.Conn, error) {
	original := sn.pb.GetDeviceId()
	if original != "" {
		if conn := h.Hub.Live(original); conn != nil {
			return conn, nil
		}
	}
	rows, err := tx.Query(ctx, "SELECT device_id::text FROM snapshot_copies WHERE snapshot_id = $1 ORDER BY device_id", sn.pb.GetSnapshotId())
	if err != nil {
		return nil, err
	}
	copies, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, id := range copies {
		if id == original {
			continue
		}
		if conn := h.Hub.Live(id); conn != nil {
			return conn, nil
		}
	}
	if original == "" && len(copies) == 0 {
		return nil, errPrecondition("no device holds the snapshot")
	}
	return nil, errUnavailable("no device that holds the snapshot has a live agent channel")
}

const templateColumns = `template_id::text, organization_id::text, name, snapshot_id::text, created_by_kind, created_by_id, create_time`

func scanTemplate(row pgx.Row) (*ownsandv1.Template, error) {
	var t ownsandv1.Template
	var kind int16
	var createdBy string
	var created time.Time
	if err := row.Scan(&t.TemplateId, &t.OrganizationId, &t.Name, &t.SnapshotId, &kind, &createdBy, &created); err != nil {
		return nil, err
	}
	t.CreatedBy = principalProto(kind, createdBy)
	t.CreateTime = ts(created)
	return &t, nil
}

func (h SnapshotHandler) CreateTemplate(ctx context.Context, req *connect.Request[ownsandv1.CreateTemplateRequest]) (*connect.Response[ownsandv1.CreateTemplateResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	var t *ownsandv1.Template
	err = h.DB.InTx(ctx, func(tx pgx.Tx) error {
		p, _, err := h.authorize(ctx, tx, orgID, authz.ActionUseSandboxes)
		if err != nil {
			return err
		}
		if err := h.checkBilling(ctx, tx, orgID, restrictWhenBlocked); err != nil {
			return err
		}
		snapshotID, err := normalizeID("snapshot_id", req.Msg.GetSnapshotId())
		if err != nil {
			return err
		}
		if err := validateName("name", req.Msg.GetName()); err != nil {
			return err
		}
		// Lock the organization row before the snapshot row, as
		// DeleteOrganization does: the template insert takes FOR KEY SHARE
		// on it through its foreign key.
		if err := lockOrganizationShare(ctx, tx, orgID); err != nil {
			return err
		}
		sn, err := loadSnapshot(ctx, tx, orgID, snapshotID, true)
		if err != nil {
			return err
		}
		if sn.pb.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			return errPrecondition("only a ready snapshot can back a template")
		}
		t, err = scanTemplate(tx.QueryRow(ctx, `INSERT INTO templates (template_id, organization_id, name, snapshot_id, created_by_kind, created_by_id, create_time)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+templateColumns, newID(), orgID, req.Msg.GetName(), sn.pb.GetSnapshotId(), int16(p.Kind), p.ID, h.now()))
		if db.IsUniqueViolation(err) {
			return errAlreadyExists("a template with this name already exists")
		}
		return err
	})
	if err != nil {
		return nil, h.internal(ctx, "create template", err)
	}
	return connect.NewResponse(&ownsandv1.CreateTemplateResponse{Template: t}), nil
}

func (h SnapshotHandler) ListTemplates(ctx context.Context, req *connect.Request[ownsandv1.ListTemplatesRequest]) (*connect.Response[ownsandv1.ListTemplatesResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	limit, after, err := pageArgs(req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := h.DB.Pool.Query(ctx, "SELECT "+templateColumns+" FROM templates WHERE organization_id = $1 AND template_id > $2 ORDER BY template_id LIMIT $3", orgID, afterKey(after), limit)
	if err != nil {
		return nil, h.internal(ctx, "list templates", err)
	}
	resp := &ownsandv1.ListTemplatesResponse{}
	resp.Templates, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ownsandv1.Template, error) {
		return scanTemplate(row)
	})
	if err != nil {
		return nil, h.internal(ctx, "list templates", err)
	}
	last := ""
	if n := len(resp.Templates); n > 0 {
		last = resp.Templates[n-1].GetTemplateId()
	}
	resp.NextPageToken = nextPageToken(len(resp.Templates), limit, last)
	return connect.NewResponse(resp), nil
}

func (h SnapshotHandler) DeleteTemplate(ctx context.Context, req *connect.Request[ownsandv1.DeleteTemplateRequest]) (*connect.Response[ownsandv1.DeleteTemplateResponse], error) {
	orgID, err := normalizeID("organization_id", req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	if _, _, err := h.authorize(ctx, h.DB.Pool, orgID, authz.ActionUseSandboxes); err != nil {
		return nil, err
	}
	templateID, err := normalizeID("template_id", req.Msg.GetTemplateId())
	if err != nil {
		return nil, err
	}
	tag, err := h.DB.Pool.Exec(ctx, "DELETE FROM templates WHERE organization_id = $1 AND template_id = $2", orgID, templateID)
	if err != nil {
		return nil, h.internal(ctx, "delete template", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, errNotFound("template")
	}
	return connect.NewResponse(&ownsandv1.DeleteTemplateResponse{}), nil
}
