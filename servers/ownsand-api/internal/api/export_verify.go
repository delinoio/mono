// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
)

// Export verification. The control plane bills snapshot storage from the part
// sizes that the agent reports, so after every upload URL of an export attempt
// expired it lists the export's parts in R2 and compares the objects with
// the manifest. A snapshot is EXPORTED, importable and billed from the
// reported sizes immediately; a failed verification turns it into
// EXPORT_FAILED and removes its manifest, so billing stops counting the parts.
// The owning contract is the Metering and Export recovery sections of
// docs/servers-ownsand-api-foundation.md.

// exportVerifyBatch bounds the rows that one verifier pass handles. Rows that
// an earlier release exported are all unverified after the migration, so the
// bound spreads their R2 listings (class A operations) over several passes.
const exportVerifyBatch = 50

// exportVerifyListTimeout bounds one R2 listing of the verifier.
const exportVerifyListTimeout = 60 * time.Second

var errExportVerifyLeaseEnded = errors.New("export verification lease period ended")

// ExportVerifyReason names why a verification failed.
type ExportVerifyReason string

// The reasons of the export_verification_failed log.
const (
	// ExportVerifyMissingAttempt means the export has no addressable parts.
	ExportVerifyMissingAttempt ExportVerifyReason = "missing_attempt"
	// ExportVerifyMissingPart means that a manifest part has no object.
	ExportVerifyMissingPart ExportVerifyReason = "missing_part"
	// ExportVerifySizeMismatch means that an object has another size than the
	// manifest part.
	ExportVerifySizeMismatch ExportVerifyReason = "size_mismatch"
	// ExportVerifyUnlistedObject means that the attempt prefix holds an
	// object that the manifest does not list.
	ExportVerifyUnlistedObject ExportVerifyReason = "unlisted_object"
)

// DefaultExportVerifyPoll is the interval of the export verifier.
const DefaultExportVerifyPoll = 30 * time.Second

func (s *Service) exportVerifyPoll() time.Duration {
	if s.Timing.ExportVerifyPoll > 0 {
		return s.Timing.ExportVerifyPoll
	}
	return DefaultExportVerifyPoll
}

// exportVerifyDelay is the wait between the completion of an export and the
// first listing: the lifetime of the upload URLs, so no URL of the attempt
// can still write an object.
func (s *Service) exportVerifyDelay() time.Duration {
	if s.Timing.ExportVerifyDelay > 0 {
		return s.Timing.ExportVerifyDelay
	}
	return signedURLLifetime
}

// exportVerifyJob is an unverified EXPORTED snapshot that is due.
type exportVerifyJob struct {
	orgID, snapshotID, commandID string
	// parts maps the part numbers of the manifest to their reported sizes.
	parts map[int32]int64
}

func (job exportVerifyJob) partsPrefix() string {
	return attemptPrefix(job.orgID, job.snapshotID, job.commandID)
}

// runExportVerifier verifies the exports while the instance holds the lease.
func (c *Control) runExportVerifier(ctx context.Context) {
	ticks := c.ExportVerifyTicks
	if ticks == nil {
		ticker := time.NewTicker(c.S.exportVerifyPoll())
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
		}
		c.RunExportVerifyOnce(ctx)
		c.RunSnapshotRetentionOnce(ctx)
	}
}

// RunSnapshotRetentionOnce makes one retention pass during the current lease
// period (retireUnbackedSnapshots). The export verifier makes one after each of
// its own passes.
func (c *Control) RunSnapshotRetentionOnce(parent context.Context) {
	s := c.S
	if s.Lease == nil {
		return
	}
	var period *lease.Period
	s.Lease.WhileHeld(func(held *lease.Period) { period = held })
	if period == nil {
		return
	}
	ctx, cancel := period.ContextUntilLoss(parent)
	defer cancel()
	if err := s.retireUnbackedSnapshots(ctx, period); err != nil && ctx.Err() == nil && !errors.Is(err, errExportVerifyLeaseEnded) {
		s.Logger.Warn("unbacked_snapshot_scan_failed", slog.Any("error", err))
	}
}

// RunExportVerifyOnce expires unfinished attempts and verifies completed
// exports during the current lease period. The pass schedules EXPORTED rows
// without export_verify_after for the end of the upload URL lifetime and skips
// listing them. Listing or apply errors leave the export unverified for retry.
func (c *Control) RunExportVerifyOnce(parent context.Context) {
	s := c.S
	if s.Lease == nil {
		return
	}
	var period *lease.Period
	s.Lease.WhileHeld(func(held *lease.Period) { period = held })
	if period == nil {
		return
	}
	ctx, cancel := period.ContextUntilLoss(parent)
	defer cancel()
	if err := s.expireExportAttempts(ctx, period); err != nil {
		if ctx.Err() != nil || errors.Is(err, errExportVerifyLeaseEnded) {
			return
		}
		s.Logger.Warn("export_attempt_expiry_scan_failed", slog.Any("error", err))
	}
	if err := s.reconcileExportExpiries(ctx); err != nil && ctx.Err() == nil {
		s.Logger.Warn("export_attempt_expiry_scan_failed", slog.String("phase", "command_readback"), slog.Any("error", err))
	}
	if s.Objects == nil {
		c.noExportVerifyStore.Do(func() {
			s.Logger.Warn("export_verification_retry", slog.String("reason", "r2_not_configured"))
		})
		return
	}
	jobs, err := s.claimExportVerifyJobs(ctx, period)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, errExportVerifyLeaseEnded) {
			s.Logger.Warn("export_verification_scan_failed", slog.Any("error", err))
		}
		// Chunks that committed before the failure advanced their rows'
		// deadlines, so verify their jobs now.
		if len(jobs) == 0 {
			return
		}
	}
	// Check the captured period directly. Its context may still be waiting
	// for cancellation to propagate, or this instance may have reacquired.
	stillHeld := func() bool {
		var current bool
		s.Lease.WhileHeld(func(held *lease.Period) { current = held == period })
		return current
	}
	for _, job := range jobs {
		if ctx.Err() != nil || !stillHeld() {
			return
		}
		var objects []objectstore.Object
		var err error
		if job.commandID != "" {
			listCtx, cancelList := context.WithTimeout(ctx, exportVerifyListTimeout)
			objects, err = s.Objects.ListPrefix(listCtx, job.partsPrefix())
			cancelList()
		}
		if ctx.Err() != nil || !stillHeld() {
			return
		}
		if err != nil {
			s.Logger.Warn("export_verification_retry", slog.String("snapshot_id", job.snapshotID), slog.String("command_id", job.commandID),
				slog.String("reason", "r2_list_failed"), slog.Any("error", err))
			continue
		}
		// A listing that reports one key with different sizes cannot decide
		// the export, so leave the row unverified and list again later.
		if key, conflicting := conflictingListedKey(objects); conflicting {
			s.Logger.Warn("export_verification_retry", slog.String("snapshot_id", job.snapshotID), slog.String("command_id", job.commandID),
				slog.String("reason", "inconsistent_listing"), slog.String("object_key", key))
			continue
		}
		err = s.applyExportVerification(ctx, period, job, objects)
		if errors.Is(err, errExportVerifyLeaseEnded) {
			return
		}
		if err != nil && ctx.Err() == nil {
			s.Logger.Warn("export_verification_retry", slog.String("snapshot_id", job.snapshotID), slog.String("command_id", job.commandID),
				slog.String("reason", "database_error"), slog.Any("error", err))
		}
	}
}

// exportVerifyClaimChunk bounds the rows that one claim transaction updates
// while it holds the shared lease row lock. A lease renewal needs a conflicting
// lock on that row, so the lock duration must not grow with exportVerifyBatch.
const exportVerifyClaimChunk = 5

// claimExportVerifyJobs schedules the first check for rows without a deadline
// and returns jobs whose deadline has passed. It claims at most exportVerifyBatch
// rows in chunks of exportVerifyClaimChunk, each in its own transaction, and
// advances the next claim time of a row before releasing its row lock so errors
// cannot keep other due jobs waiting. The R2 listing runs outside the
// transaction. When applying a result, the verifier locks the row again and
// checks that it still names the same attempt.
//
// A chunk keeps the shared lease row lock only for its fenced updates; it reads
// the manifests before taking that lock. A failure after an earlier chunk
// committed returns the jobs of the committed chunks together with the error.
func (s *Service) claimExportVerifyJobs(ctx context.Context, period *lease.Period) ([]exportVerifyJob, error) {
	// One time sample serves every chunk, so a row that an earlier chunk
	// advanced past it is not due again in this pass.
	now := s.now()
	var jobs []exportVerifyJob
	for claimed := 0; claimed < exportVerifyBatch; {
		limit := min(exportVerifyClaimChunk, exportVerifyBatch-claimed)
		chunk, due, err := s.claimExportVerifyChunk(ctx, period, now, limit)
		jobs = append(jobs, chunk...)
		if err != nil {
			return jobs, err
		}
		claimed += due
		if due < limit {
			break
		}
	}
	return jobs, nil
}

// claimExportVerifyChunk claims up to limit due rows in one transaction and
// returns their jobs and the number of rows it claimed.
func (s *Service) claimExportVerifyChunk(ctx context.Context, period *lease.Period, now time.Time, limit int) ([]exportVerifyJob, int, error) {
	type scheduledVerification struct {
		snapshotID string
		after      time.Time
	}
	var jobs []exportVerifyJob
	var scheduled []scheduledVerification
	var claimed int
	// claims records the deadline that each claimed row got, and callbackDone
	// is set when the callback succeeded, so only the COMMIT result is open.
	claims := map[string]time.Time{}
	callbackDone := false
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		type row struct {
			snapshotID, orgID, commandID string
			after                        *time.Time
			parts                        map[int32]int64
		}
		rows, err := tx.Query(ctx, `SELECT snapshot_id::text, organization_id::text, COALESCE(export_command_id::text, ''), export_verify_after
			FROM snapshots WHERE export_state = $1 AND NOT export_verified AND (export_verify_after IS NULL OR export_verify_after <= $2)
			ORDER BY export_verify_after NULLS FIRST, snapshot_id LIMIT $3 FOR UPDATE SKIP LOCKED`,
			int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED), now, limit)
		if err != nil {
			return err
		}
		due, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var d row
			if err := r.Scan(&d.snapshotID, &d.orgID, &d.commandID, &d.after); err != nil {
				return row{}, err
			}
			return d, nil
		})
		if err != nil || len(due) == 0 {
			return err
		}
		claimed = len(due)
		// Read the manifests before the shared lease lock: the snapshot row
		// locks already keep them stable, and the lease lock must not wait
		// for these reads.
		for i := range due {
			if due[i].after == nil {
				continue
			}
			if due[i].parts, err = loadManifest(ctx, tx, due[i].snapshotID); err != nil {
				return err
			}
		}
		// Lock snapshots first so a wait on them cannot stall takeover.
		// The shared lease lock serializes the claim commit with takeover.
		expiry, err := period.LockRow(ctx, tx)
		if err != nil {
			return err
		}
		if expiry.IsZero() {
			return errExportVerifyLeaseEnded
		}
		retryAfter := now.Add(s.exportVerifyPoll())
		// The pass cutoff only selects due rows. A row without a deadline can
		// be committed after that sample and be read by a later chunk, so its
		// first-sight delay starts at a fresh sample taken at this claim.
		var firstSight time.Time
		for _, r := range due {
			after := retryAfter
			if r.after == nil {
				if firstSight.IsZero() {
					firstSight = s.now()
				}
				// Upload URLs can still be valid for a full lifetime.
				after = firstSight.Add(s.exportVerifyDelay())
			}
			err := tx.QueryRow(ctx, `UPDATE snapshots SET export_verify_after = $2 WHERE snapshot_id = $1
				AND clock_timestamp() < $3::timestamptz RETURNING export_verify_after`, r.snapshotID, after, expiry).Scan(&after)
			if errors.Is(err, pgx.ErrNoRows) {
				return errExportVerifyLeaseEnded
			}
			if err != nil {
				return err
			}
			claims[r.snapshotID] = after
			if r.after == nil {
				scheduled = append(scheduled, scheduledVerification{snapshotID: r.snapshotID, after: after})
				continue
			}
			jobs = append(jobs, exportVerifyJob{orgID: r.orgID, snapshotID: r.snapshotID, commandID: r.commandID, parts: r.parts})
		}
		callbackDone = true
		return nil
	})
	if err != nil && callbackDone && claimed > 0 && db.IsCommitOutcomeUnknown(err) {
		// The COMMIT reply can be lost after PostgreSQL committed the claim.
		// Later passes skip rows with a deadline, so report the committed
		// outcome now; a confirmed rollback keeps the error.
		if s.exportClaimCommitted(ctx, claims) {
			err = nil
		}
	}
	if err != nil {
		return nil, 0, err
	}
	for _, r := range scheduled {
		s.Logger.InfoContext(ctx, "export_verification_scheduled", slog.String("snapshot_id", r.snapshotID), slog.Time("verify_after", r.after.UTC()))
	}
	return jobs, claimed, nil
}

// exportClaimCommitted reports whether every claimed row holds the deadline that
// the claim transaction set, which shows that the transaction committed. The
// claim is atomic, so a row with another deadline means a rollback. It returns
// false when the state cannot be read.
func (s *Service) exportClaimCommitted(ctx context.Context, claims map[string]time.Time) bool {
	for snapshotID, want := range claims {
		var got *time.Time
		if err := s.DB.Pool.QueryRow(ctx, "SELECT export_verify_after FROM snapshots WHERE snapshot_id = $1", snapshotID).Scan(&got); err != nil {
			return false
		}
		if got == nil || !got.Equal(want) {
			return false
		}
	}
	return true
}

// unbackedSnapshotCondition selects the snapshots (alias s) that have no
// source left and that nothing can restore: detached, with a failed export, no
// registered copy and no sandbox that is still being created from them. $1 is
// the EXPORT_FAILED export state and $2 the CREATING sandbox state.
//
// The CREATING sandbox is the durable record of a pending import. It stays
// CREATING while the agent downloads, while the server applies the import
// result and, after a lost channel, until the state report that recovers the
// copy.
const unbackedSnapshotCondition = `s.device_id IS NULL AND s.export_state = $1
	AND NOT EXISTS (SELECT 1 FROM snapshot_copies c WHERE c.snapshot_id = s.snapshot_id)
	AND NOT EXISTS (SELECT 1 FROM sandboxes sb WHERE sb.organization_id = s.organization_id
		AND sb.resolved_snapshot_id = s.snapshot_id AND sb.agent_state = $2)`

// retireUnbackedSnapshotTx deletes the snapshot and its templates, and starts
// the clean-up of its objects, when unbackedSnapshotCondition holds, no import
// of it is assigned to a channel (a deleted sandbox does not stop a running
// download) and no successful result of it is still being recorded. The caller holds the snapshot row FOR UPDATE, so no copy
// can register meanwhile, and the lease row lock whose expiry it passes. It
// reports whether it deleted the snapshot.
func (s *Service) retireUnbackedSnapshotTx(ctx context.Context, tx pgx.Tx, orgID, snapshotID string, expiry time.Time) (bool, error) {
	// Check the in-memory imports first: one that ends after this check still
	// has a CREATING sandbox or a registered copy for the query below.
	if s.imports.running(snapshotID) {
		return false, nil
	}
	var unbacked int
	err := tx.QueryRow(ctx, "SELECT 1 FROM snapshots s WHERE "+unbackedSnapshotCondition+`
		AND s.snapshot_id = $3 AND clock_timestamp() < $4::timestamptz`,
		int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED),
		int16(ownsandv1.SandboxState_SANDBOX_STATE_CREATING), snapshotID, expiry).Scan(&unbacked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A detached snapshot without copies has no holder to notify.
	if err := s.deleteSnapshotRecordTx(ctx, tx, orgID, snapshotID); err != nil {
		return false, err
	}
	return true, nil
}

// retireUnbackedSnapshots retires the snapshots that match the retention rule
// but that no verification retired: the failed verification kept them for a
// pending import that then ended without a copy (a rejected or expired import,
// or a sandbox that reconciliation or a deletion ended), or an earlier release
// left them behind. Nothing else would settle such a record, because the
// verifier lists EXPORTED rows only. Each snapshot has its own transaction, and
// a pass handles at most exportVerifyBatch of them.
func (s *Service) retireUnbackedSnapshots(ctx context.Context, period *lease.Period) error {
	type candidate struct{ SnapshotID, OrgID string }
	rows, err := s.DB.Pool.Query(ctx, "SELECT s.snapshot_id::text, s.organization_id::text FROM snapshots s WHERE "+unbackedSnapshotCondition+`
		ORDER BY s.snapshot_id LIMIT $3`,
		int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED),
		int16(ownsandv1.SandboxState_SANDBOX_STATE_CREATING), exportVerifyBatch)
	if err != nil {
		return err
	}
	candidates, err := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
	if err != nil {
		return err
	}
	for _, c := range candidates {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var retired, callbackDone bool
		err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
			// Lock the snapshot before the lease row, like every verifier write.
			var locked int
			err := tx.QueryRow(ctx, "SELECT 1 FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", c.SnapshotID).Scan(&locked)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			expiry, err := period.LockRow(ctx, tx)
			if err != nil {
				return err
			}
			if expiry.IsZero() {
				return errExportVerifyLeaseEnded
			}
			retired, err = s.retireUnbackedSnapshotTx(ctx, tx, c.OrgID, c.SnapshotID, expiry)
			callbackDone = err == nil
			return err
		})
		if err != nil && callbackDone && retired && db.IsCommitOutcomeUnknown(err) && s.snapshotAbsent(ctx, c.SnapshotID) {
			err = nil
		}
		if errors.Is(err, errExportVerifyLeaseEnded) {
			return err
		}
		if err != nil {
			if ctx.Err() == nil {
				s.Logger.Warn("unbacked_snapshot_retirement_retry", slog.String("snapshot_id", c.SnapshotID), slog.Any("error", err))
			}
			continue
		}
		if retired {
			s.logSnapshotRetired(ctx, c.OrgID, c.SnapshotID)
		}
	}
	return nil
}

// snapshotAbsent reports whether the snapshot record is gone. It returns false
// when the state cannot be read.
func (s *Service) snapshotAbsent(ctx context.Context, snapshotID string) bool {
	var exists bool
	err := s.DB.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM snapshots WHERE snapshot_id = $1)", snapshotID).Scan(&exists)
	return err == nil && !exists
}

func (s *Service) logSnapshotRetired(ctx context.Context, orgID, snapshotID string) {
	s.Logger.InfoContext(ctx, "unbacked_snapshot_retired", slog.String("organization_id", orgID), slog.String("snapshot_id", snapshotID))
}

// loadManifest returns the part sizes that the agent reported for snapshotID.
func loadManifest(ctx context.Context, q pgx.Tx, snapshotID string) (map[int32]int64, error) {
	rows, err := q.Query(ctx, "SELECT part_number, size_bytes FROM snapshot_parts WHERE snapshot_id = $1", snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	parts := map[int32]int64{}
	for rows.Next() {
		var n int32
		var size int64
		if err := rows.Scan(&n, &size); err != nil {
			return nil, err
		}
		parts[n] = size
	}
	return parts, rows.Err()
}

// conflictingListedKey returns the first listed key (in listing order) that
// appears with different sizes, in any order and across pages, and whether such
// a key exists. R2 can return a listing that mixes object versions while a
// part is replaced; the sizes then do not describe one stable state. Repeated
// entries of the same key with the same size are consistent and tolerated.
func conflictingListedKey(objects []objectstore.Object) (string, bool) {
	sizes := make(map[string]int64, len(objects))
	for _, o := range objects {
		if size, seen := sizes[o.Key]; seen && size != o.Size {
			return o.Key, true
		}
		sizes[o.Key] = o.Size
	}
	return "", false
}

// compareExport compares the listed objects of an export with its manifest.
// It returns the reason of the first difference and the object key it concerns,
// checking the missing parts, then the sizes, then the unlisted objects, or an
// empty reason when the keys equal the manifest's part keys and every size
// matches.
func compareExport(job exportVerifyJob, objects []objectstore.Object) (ExportVerifyReason, string) {
	if job.commandID == "" {
		return ExportVerifyMissingAttempt, ""
	}
	sizes := make(map[string]int64, len(objects))
	for _, o := range objects {
		sizes[o.Key] = o.Size
	}
	numbers := make([]int32, 0, len(job.parts))
	for n := range job.parts {
		numbers = append(numbers, n)
	}
	slices.Sort(numbers)
	manifest := make(map[string]struct{}, len(numbers))
	prefix := job.partsPrefix()
	for _, n := range numbers {
		key := partKey(prefix, n)
		if _, listed := sizes[key]; !listed {
			return ExportVerifyMissingPart, key
		}
		manifest[key] = struct{}{}
	}
	for _, n := range numbers {
		key := partKey(prefix, n)
		if sizes[key] != job.parts[n] {
			return ExportVerifySizeMismatch, key
		}
	}
	for _, o := range objects {
		if _, ok := manifest[o.Key]; !ok {
			return ExportVerifyUnlistedObject, o.Key
		}
	}
	return "", ""
}

type exportApplyOutcomeKind int

const (
	// exportApplyUnknown means that the row cannot be read or still shows the
	// state before the apply, so the transaction was rolled back.
	exportApplyUnknown exportApplyOutcomeKind = iota
	// exportApplyCommitted means that the row shows the applied result.
	exportApplyCommitted
	// exportApplyStale means that the row was deleted or changed to another
	// attempt or state, so the result does not apply any more.
	exportApplyStale
)

// exportApplyOutcome reads the row after an ambiguous apply commit.
func (s *Service) exportApplyOutcome(ctx context.Context, job exportVerifyJob, match bool) exportApplyOutcomeKind {
	var export int16
	var owner string
	var verified bool
	err := s.DB.Pool.QueryRow(ctx, "SELECT export_state, COALESCE(export_command_id::text, ''), export_verified FROM snapshots WHERE snapshot_id = $1", job.snapshotID).
		Scan(&export, &owner, &verified)
	if errors.Is(err, pgx.ErrNoRows) {
		if match {
			return exportApplyStale
		}
		// A mismatch can retire the snapshot in the same transaction. Only the
		// verifier records a clean-up job for the prefix of an EXPORTED
		// attempt, so the job shows that the transaction committed, and not
		// that another writer deleted the row after a rollback.
		var queued bool
		if err := s.DB.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM r2_cleanup_jobs WHERE organization_id = $1 AND prefix = $2)",
			job.orgID, job.partsPrefix()).Scan(&queued); err != nil {
			return exportApplyUnknown
		}
		if queued {
			return exportApplyCommitted
		}
		return exportApplyStale
	}
	if err != nil {
		return exportApplyUnknown
	}
	state := ownsandv1.SnapshotExportState(export)
	if owner != job.commandID {
		return exportApplyStale
	}
	switch {
	case match && state == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED && verified:
		return exportApplyCommitted
	case !match && state == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED:
		return exportApplyCommitted
	case state == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED && !verified:
		return exportApplyUnknown // Still unverified: rolled back.
	}
	return exportApplyStale
}

// applyExportVerification records the outcome of a verification. It locks the
// row again and does nothing when the snapshot was deleted, is no longer
// EXPORTED, was exported again, or was verified meanwhile. A match marks the
// row verified. A difference fails the export like a failed export attempt:
// the snapshot becomes EXPORT_FAILED, its manifest is removed so that billing
// stops counting the reported sizes, and a clean-up job deletes the export's
// parts. When that leaves a detached snapshot without any backing, the same
// transaction retires it (retireUnbackedSnapshotTx).
func (s *Service) applyExportVerification(ctx context.Context, period *lease.Period, job exportVerifyJob, objects []objectstore.Object) error {
	reason, key := compareExport(job, objects)
	var applied, retired, callbackDone bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var export int16
		var owner string
		var verified, detached bool
		err := tx.QueryRow(ctx, "SELECT export_state, COALESCE(export_command_id::text, ''), export_verified, device_id IS NULL FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", job.snapshotID).
			Scan(&export, &owner, &verified, &detached)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // deleted meanwhile; its clean-up job removes the parts
		}
		if err != nil {
			return err
		}
		if ownsandv1.SnapshotExportState(export) != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED || owner != job.commandID || verified {
			return nil
		}
		// The snapshot row is already locked. Check the lease at the
		// write and hold its shared lock through the result's commit.
		expiry, err := period.LockRow(ctx, tx)
		if err != nil {
			return err
		}
		if expiry.IsZero() {
			return errExportVerifyLeaseEnded
		}
		var updated pgconn.CommandTag
		if reason == "" {
			updated, err = tx.Exec(ctx, `UPDATE snapshots SET export_verified = true WHERE snapshot_id = $1
				AND clock_timestamp() < $2::timestamptz`, job.snapshotID, expiry)
		} else {
			updated, err = tx.Exec(ctx, `UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1
				AND clock_timestamp() < $3::timestamptz`, job.snapshotID,
				int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED), expiry)
		}
		if err != nil {
			return err
		}
		if updated.RowsAffected() == 0 {
			return errExportVerifyLeaseEnded
		}
		if reason != "" {
			if _, err := tx.Exec(ctx, "DELETE FROM snapshot_parts WHERE snapshot_id = $1", job.snapshotID); err != nil {
				return err
			}
			if job.commandID != "" {
				if err := s.startCleanupJobTx(ctx, tx, job.orgID, job.partsPrefix(), job.snapshotID); err != nil {
					return err
				}
			}
			// A snapshot with a device keeps its original copy there.
			if detached {
				if retired, err = s.retireUnbackedSnapshotTx(ctx, tx, job.orgID, job.snapshotID, expiry); err != nil {
					return err
				}
			}
		}
		applied = true
		callbackDone = true
		return nil
	})
	if err != nil && callbackDone && applied && db.IsCommitOutcomeUnknown(err) {
		// The COMMIT reply can be lost after PostgreSQL committed the result.
		// Later passes skip a verified or failed row, so resolve the outcome
		// from the stored row. A confirmed rollback keeps the error, and a row
		// that another writer changed meanwhile is stale and stays silent.
		switch s.exportApplyOutcome(ctx, job, reason == "") {
		case exportApplyCommitted:
			err = nil
		case exportApplyStale:
			return nil
		}
	}
	if err != nil || !applied {
		return err
	}
	if reason == "" {
		s.Logger.InfoContext(ctx, "export_verified", slog.String("snapshot_id", job.snapshotID), slog.String("command_id", job.commandID), slog.Int("parts", len(job.parts)))
		return nil
	}
	s.Logger.WarnContext(ctx, "export_verification_failed", slog.String("snapshot_id", job.snapshotID), slog.String("command_id", job.commandID),
		slog.String("reason", string(reason)), slog.String("object_key", key))
	if retired {
		s.logSnapshotRetired(ctx, job.orgID, job.snapshotID)
	}
	return nil
}
