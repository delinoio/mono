// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/internal/backoff"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/prototime"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// maxSnapshotParts bounds the part numbers of one export.
const maxSnapshotParts = 10000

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
// of the attempt and device that the snapshot row names in the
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
// terminal state of the same attempt before the retry can look like a lost
// commit. The expiry worker records its transition separately, so a retry
// recognizes that case as stale.
func (s *Service) applyExportResult(ctx context.Context, info commandInfo, commandID string, res *ownsandv1.AgentCommandResult, pending *exportCommitPending) error {
	var outcome *snapshotExportOutcome
	var callbackDone bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var export int16
		var owner, ownerDevice string
		var partSizeLimit int64
		var started *time.Time
		err := tx.QueryRow(ctx, `SELECT export_state, COALESCE(export_command_id::text, ''), COALESCE(export_device_id::text, ''), export_part_size_bytes, export_started_at
			FROM snapshots WHERE snapshot_id = $1 FOR UPDATE`, info.snapshotID).Scan(&export, &owner, &ownerDevice, &partSizeLimit, &started)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // deleted meanwhile; its clean-up job removes the parts
		}
		if err != nil {
			return err
		}
		state := ownsandv1.SnapshotExportState(export)
		if p := pending.outcome; p != nil && owner == commandID && state == p.state() {
			if state == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED {
				var expired bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM snapshot_export_expired_channels
					WHERE snapshot_id = $1 AND command_id = $2)`, info.snapshotID, commandID).Scan(&expired); err != nil {
					return err
				}
				if expired {
					s.Logger.InfoContext(ctx, "export_result_stale", slog.String("snapshot_id", info.snapshotID),
						slog.String("command_id", commandID), slog.String("reason", exportAttemptDeadlineExceeded))
					return nil
				}
			}
			// The COMMIT of an earlier attempt succeeded and only its reply
			// was lost. Nothing is applied again, and the outcome is logged
			// once after this read-only transaction commits.
			outcome = p
			callbackDone = true
			return nil
		}
		if state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING || owner != commandID || ownerDevice != info.deviceID {
			s.Logger.InfoContext(ctx, "export_result_stale", slog.String("snapshot_id", info.snapshotID), slog.String("command_id", commandID),
				slog.String("current_command_id", owner), slog.String("export_state", ownsandv1.SnapshotExportState(export).String()))
			return nil
		}
		if s.exportDeadlineReached(started) {
			s.Logger.InfoContext(ctx, "export_result_stale", slog.String("snapshot_id", info.snapshotID),
				slog.String("command_id", commandID), slog.String("reason", exportAttemptDeadlineExceeded))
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
		case partSizeLimit <= 0 || partSizeLimit > config.MaxSnapshotPartSizeBytes:
			reason = "invalid_part"
		case result == nil || len(result.GetParts()) == 0:
			reason = "no_parts"
		default:
			// Reject duplicate part numbers before the manifest insert so a
			// part key conflict cannot abort the failure transition.
			seen := make(map[int32]struct{}, len(result.GetParts()))
			var highest int32
			for _, part := range result.GetParts() {
				if part.GetPartNumber() < 1 || part.GetPartNumber() > maxSnapshotParts || len(part.GetSha256()) != 32 || part.GetSizeBytes() < 0 || part.GetSizeBytes() > partSizeLimit {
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
		now := s.now()
		resume, err := billing.ChargeExport(ctx, tx, info.orgID, now, sizes)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE snapshots SET export_state = $2, export_verified = false, export_verify_after = $3, storage_resume_at = $4 WHERE snapshot_id = $1",
			info.snapshotID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED), now.Add(s.exportVerifyDelay()), resume); err != nil {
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
// application until Timing.ExportFailTimeout ends. If the update changes the
// row, the same transaction records a clean-up job for the attempt's prefix.
// The owner channel can obtain upload URLs before it receives the command.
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
		applied, err := s.releaseUnsentExport(dbCtx, orgID, snapshotID, commandID)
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

func (s *Service) releaseUnsentExport(ctx context.Context, orgID, snapshotID, commandID string) (bool, error) {
	var applied bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Lock by identity first. An attempt predicate in the locking
		// statement could miss the old row version without waiting for
		// the original claim transaction to settle. The lock also waits for
		// any signer to record its upload URL expiries before cleanup.
		var exists int
		err := tx.QueryRow(ctx, "SELECT 1 FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 FOR UPDATE", orgID, snapshotID).Scan(&exists)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// The export fail fault fixture matches this query's predicate.
		tag, err := tx.Exec(ctx, "UPDATE snapshots SET export_state = $3 WHERE snapshot_id = $1 AND export_command_id = $2 AND export_state = $4",
			snapshotID, commandID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED), int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		applied = true
		return s.startCleanupJobTx(ctx, tx, orgID, attemptPrefix(orgID, snapshotID, commandID), snapshotID)
	})
	return applied && err == nil, err
}

// failExportTx sets the EXPORTING snapshot snapshotID to EXPORT_FAILED and
// records a clean-up job for the objects that the attempt attemptID may have
// uploaded. The caller holds
// the snapshot row with FOR UPDATE, so the job's final_sweep_after is
// computed after the last upload URL of the attempt was signed: the attempt
// can sign no more URL once the row is not EXPORTING. The failed attempt's
// objects never outlive the sweep, and a retry writes to the prefix of its
// own attempt. The caller logs the returned outcome after commit.
func (s *Service) failExportTx(ctx context.Context, tx pgx.Tx, orgID, snapshotID, attemptID, reason string) (*snapshotExportOutcome, error) {
	if _, err := tx.Exec(ctx, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1", snapshotID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)); err != nil {
		return nil, err
	}
	// Without an attempt ID there is no safe attempt prefix to sweep.
	if attemptID != "" {
		if err := s.startCleanupJobTx(ctx, tx, orgID, attemptPrefix(orgID, snapshotID, attemptID), snapshotID); err != nil {
			return nil, err
		}
	}
	return &snapshotExportOutcome{snapshotID: snapshotID, commandID: attemptID, reason: reason}, nil
}

// attemptPrefix is the R2 key prefix of the objects of one export attempt.
func attemptPrefix(orgID, snapshotID, attemptID string) string {
	return snapshotPrefix(orgID, snapshotID) + "attempts/" + attemptID + "/"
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
	// A valid snapshot ID is normalized once, so the lookup, the log and every
	// grant (granted or denied) carry the lowercase text whatever hex case the
	// agent sent. An invalid ID is echoed as received and logged as empty.
	snapshotID := r.GetSnapshotId()
	snapshotIDValid := validID(snapshotID)
	if snapshotIDValid {
		snapshotID = canonicalID(snapshotID)
	}
	grant := &ownsandv1.SignedUrlGrant{RequestId: r.GetRequestId(), SnapshotId: snapshotID, Operation: r.GetOperation()}
	envelope := &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_SignedUrlGrant{SignedUrlGrant: grant}}
	send := func() error { return conn.Send(ctx, envelope) }
	// deny is the one path of every refusal, early or in the transaction: it
	// logs exactly one signed_url_denied and sends the error grant. The reason
	// is a fixed message. A snapshot ID that fails validation is raw client
	// input, so it is logged as empty; no URL or credential is logged.
	deny := func(code ownsandv1.ErrorCode, msg string) error {
		loggedSnapshotID := snapshotID
		if !snapshotIDValid {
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
	if !snapshotIDValid || len(r.GetPartNumbers()) == 0 || len(r.GetPartNumbers()) > maxSnapshotParts {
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
		sn, err := loadSnapshotShared(ctx, tx, conn.OrganizationID, snapshotID)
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
		switch r.GetOperation() {
		case ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_UPLOAD:
			// The owner is the channel that received the command of the
			// attempt: a channel that replaced it gets no URL. The owner
			// device is the one that runs the attempt, which is not the
			// original device when an imported copy runs the export.
			if sn.pb.GetExportState() != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING ||
				sn.exportCommandID == "" || sn.exportDeviceID != conn.DeviceID || sn.exportChannelID != conn.ID {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "the snapshot is not being exported by this channel")
			}
			if s.exportDeadlineReached(sn.exportStartedAt) {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, exportDeadlineReason)
			}
			if attempt := r.GetExportAttemptId(); attempt != "" {
				if attempt != sn.exportCommandID {
					return refuse(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "the export attempt is no longer current")
				}
			} else {
				// An older request has no attempt ID. After an expiry on
				// this channel it could name either the old or new attempt.
				var expired bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM snapshot_export_expired_channels
					WHERE snapshot_id = $1 AND channel_id = $2)`, snapshotID, conn.ID).Scan(&expired); err != nil {
					return err
				}
				if expired {
					return refuse(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "an export attempt ID is required after a timeout on this channel")
				}
			}
			presign = s.Objects.PresignPut
		case ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD:
			if sn.pb.GetExportState() != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED || sn.exportCommandID == "" ||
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
		default:
			return refuse(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "invalid operation")
		}
		prefix := attemptPrefix(conn.OrganizationID, sn.pb.GetSnapshotId(), sn.exportCommandID)
		var urls []*ownsandv1.SignedPartUrl
		var latestExpiry time.Time
		for _, n := range r.GetPartNumbers() {
			if n < 1 || n > maxSnapshotParts {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "invalid part number")
			}
			u, exp, err := presign(partKey(prefix, n), signedURLLifetime)
			if err != nil {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "signing failed")
			}
			urls = append(urls, &ownsandv1.SignedPartUrl{PartNumber: n, Url: u, ExpireTime: prototime.Timestamp(exp)})
			if exp.After(latestExpiry) {
				latestExpiry = exp
			}
		}
		if r.GetOperation() == ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_UPLOAD {
			if s.exportDeadlineReached(sn.exportStartedAt) {
				return refuse(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, exportDeadlineReason)
			}
			// The deletion that waits for this row's lock records its
			// clean-up job after this commit and keeps its final sweep
			// behind this expiry whatever its own clock reads.
			if err := recordUploadExpiryTx(ctx, tx, conn.OrganizationID, sn.pb.GetSnapshotId(), latestExpiry); err != nil {
				return err
			}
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

const exportDeadlineReason = "the export attempt deadline has passed"

type exportAttemptSupportKey struct{}

var errExportClaimEnded = errors.New("the export claim ended before dispatch")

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
		if h.exportQuotaEnabled() {
			// Serialize per-organization export quota checks before locking any
			// snapshot row so concurrent exports of different snapshots cannot
			// race past the cap or deadlock.
			if err := lockOrgExportQuotaTx(ctx, tx, orgID); err != nil {
				return err
			}
		}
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
			live := h.Hub.Live(sn.exportDeviceID)
			if sn.exportDeviceID != "" && sn.exportCommandID != "" && sn.exportChannelID != "" && (live == nil || live.ID == sn.exportChannelID) {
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
		if err := h.checkExportQuotaTx(ctx, tx, orgID, sn); err != nil {
			return err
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
		sn, err = scanSnapshot(tx.QueryRow(ctx, `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5, export_device_id = $6, export_owner_command_id = $4, export_started_at = $7
			WHERE snapshot_id = $1 RETURNING `+snapshotColumns,
			sn.pb.GetSnapshotId(), int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING), h.SnapshotPartSizeBytes, commandID, conn.ID, conn.DeviceID, h.now()))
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
		if err := h.sendClaimedExport(ctx, conn, orgID, snapshotID, commandID); err != nil {
			// The send failed before the command was queued, often because
			// the request context ended; the helper ends the attempt on a
			// context that does not depend on it.
			h.failUnsentExport(ctx, conn, orgID, snapshotID, commandID, exportSendFailed, slog.Any("send_error", err))
			return nil, errUnavailable("the agent channel closed")
		}
	}
	return connect.NewResponse(&ownsandv1.ExportSnapshotResponse{Snapshot: sn.pb}), nil
}

// sendClaimedExport checks the claim after registering its command. A deadline
// can commit before registration, in which case a refused send drops the record.
// If expiry commits after the check, the worker can find the registered command.
func (s *Service) sendClaimedExport(ctx context.Context, conn *hub.Conn, orgID, snapshotID, commandID string) error {
	info := commandInfo{kind: cmdExportSnapshot, orgID: orgID, snapshotID: snapshotID}
	cmd := &ownsandv1.AgentCommand{CommandId: commandID, Command: &ownsandv1.AgentCommand_ExportSnapshot{ExportSnapshot: &ownsandv1.ExportSnapshotCommand{
		SnapshotId: snapshotID, PartSizeBytes: s.SnapshotPartSizeBytes,
	}}}
	_, err := s.sendAgentCommand(ctx, conn, info, cmd, func(ctx context.Context, env *ownsandv1.AgentEnvelope) error {
		var active bool
		err := s.DB.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM snapshots WHERE snapshot_id = $1 AND organization_id = $2
			AND export_command_id = $3 AND export_channel_id = $4 AND export_state = $5)`, snapshotID, orgID, commandID,
			conn.ID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING)).Scan(&active)
		if err != nil {
			return err
		}
		if !active {
			return errExportClaimEnded
		}
		return conn.Send(ctx, env)
	})
	return err
}

// pickExportOwner selects a live agent channel for a new export attempt of
// sn, whose row the caller holds with FOR UPDATE. The original
// device runs it while it has a live channel. Otherwise an imported copy
// does: the first device (in ID order) that holds a copy row and has a live
// channel. The original is gone after DeviceService.RemoveDevice detached an
// exported snapshot, and a retry of a failed verification must not depend on
// it, because the snapshot stays usable on its copies. A copy row exists
// only for a device that registered a successful import or reported the
// snapshot, and the device removal and the state reports delete it, so a
// copy device is eligible while the row exists and its channel is live. The
// call skips a channel with a timed-out attempt if the agent cannot include
// the attempt ID in its upload URL requests. It takes no device row lock.
func (h SnapshotHandler) pickExportOwner(ctx context.Context, tx pgx.Tx, sn *snapshotRow) (*hub.Conn, error) {
	rows, err := tx.Query(ctx, "SELECT channel_id::text FROM snapshot_export_expired_channels WHERE snapshot_id = $1 AND channel_id IS NOT NULL", sn.pb.GetSnapshotId())
	if err != nil {
		return nil, err
	}
	fenced, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	legacyBlocked := false
	eligible := func(deviceID string) *hub.Conn {
		conn := h.Hub.Live(deviceID)
		if conn != nil && conn.Value(exportAttemptSupportKey{}) != true && slices.Contains(fenced, conn.ID) {
			legacyBlocked = true
			return nil
		}
		return conn
	}
	original := sn.pb.GetDeviceId()
	if original != "" {
		if conn := eligible(original); conn != nil {
			return conn, nil
		}
	}
	rows, err = tx.Query(ctx, "SELECT device_id::text FROM snapshot_copies WHERE snapshot_id = $1 ORDER BY device_id", sn.pb.GetSnapshotId())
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
		if conn := eligible(id); conn != nil {
			return conn, nil
		}
	}
	if legacyBlocked {
		return nil, errUnavailable("the previous export attempt timed out and its agent must upgrade or reconnect before retrying")
	}
	if original == "" && len(copies) == 0 {
		return nil, errPrecondition("no device holds the snapshot")
	}
	return nil, errUnavailable("no device that holds the snapshot has a live agent channel")
}

// recordUploadExpiryTx records expiry as the latest expiry of the upload URLs
// of the snapshot when it is later than the recorded one. The caller holds the
// snapshot row with FOR SHARE, so a deletion of the snapshot or of its
// organization, which waits for that lock, records its clean-up job after
// this transaction commits.
func recordUploadExpiryTx(ctx context.Context, tx pgx.Tx, orgID, snapshotID string, expiry time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO snapshot_upload_expiries (snapshot_id, organization_id, expire_time)
		VALUES ($1, $2, $3)
		ON CONFLICT (snapshot_id) DO UPDATE SET expire_time = GREATEST(snapshot_upload_expiries.expire_time, EXCLUDED.expire_time)`,
		snapshotID, orgID, expiry)
	return err
}
