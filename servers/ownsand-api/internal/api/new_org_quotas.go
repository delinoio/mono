// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// Default new-organization resource quota values.
const (
	DefaultNewOrgQuotaAge              = 14 * 24 * time.Hour
	DefaultNewOrgMaxExportedSnapshots  = 5
	DefaultNewOrgMaxExportBytes        = 20 << 30 // 20 GiB
	DefaultNewOrgDailyRelayEgressBytes = 5 << 30  // 5 GiB
)

// NewOrgQuotas limits cost-bearing resources for newly created organizations
// (organizations whose age from organizations.create_time is less than Age).
// A non-positive Age disables new-organization quotas. A non-positive cap
// disables that individual limit.
type NewOrgQuotas struct {
	// Age is how long after organizations.create_time an organization is
	// subject to new-organization quotas. Values <= 0 disable new-org quotas.
	Age time.Duration
	// MaxExportedSnapshots is the maximum count of snapshots with export_state
	// in (EXPORTING, EXPORTED) for a new organization.
	MaxExportedSnapshots int
	// MaxExportBytes is the maximum total bytes across EXPORTING and EXPORTED
	// snapshots for a new organization.
	MaxExportBytes int64
	// DailyRelayEgressBytes is the maximum relay egress bytes per UTC day for
	// a new organization.
	DailyRelayEgressBytes int64
}

// DefaultNewOrgQuotas returns the production new-organization quota defaults.
func DefaultNewOrgQuotas() NewOrgQuotas {
	return NewOrgQuotas{
		Age:                   DefaultNewOrgQuotaAge,
		MaxExportedSnapshots:  DefaultNewOrgMaxExportedSnapshots,
		MaxExportBytes:        DefaultNewOrgMaxExportBytes,
		DailyRelayEgressBytes: DefaultNewOrgDailyRelayEgressBytes,
	}
}

// pendingUsageReader is optionally implemented by UsageRecorder so quota checks
// include unflushed in-memory usage.
type pendingUsageReader interface {
	PendingQuantitySince(orgID string, meter ownsandv1.BillingMeter, since time.Time) int64
}

// pendingSnapshotReader is optionally implemented by UsageRecorder (such as
// *billing.Metering) so quota checks read a flush-consistent sum of persisted
// and in-memory usage without double-counting receipt-backed pending batches.
type pendingSnapshotReader interface {
	PendingSnapshotSince(orgID string, meter ownsandv1.BillingMeter, since time.Time) billing.PendingSnapshot
	SealSeq() uint64
	WithFlushLock(fn func() error) error
}

func errNewOrgQuotaExceeded(msg string) error {
	return errorFromDetail(&ownsandv1.ErrorDetail{
		Code:    ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED,
		Message: msg,
	})
}

func errRelayEgressQuotaExceeded() error {
	return errNewOrgQuotaExceeded("new-organization daily relay egress quota exceeded")
}

func (s *Service) exportQuotaEnabled() bool {
	q := s.NewOrgQuotas
	return q.Age > 0 && (q.MaxExportedSnapshots > 0 || q.MaxExportBytes > 0)
}

// lockOrgExportQuotaTx takes the per-organization transaction-scoped advisory
// lock that serializes ExportSnapshot quota checks for orgID. It runs before
// locking any snapshot row so concurrent exports for different snapshots of
// the same organization cannot deadlock or race past the quota.
func lockOrgExportQuotaTx(ctx context.Context, tx pgx.Tx, orgID string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('ownsand.org-export-quota:' || $1::text, 0))", orgID)
	return err
}

// snapshotQuotaBytes returns the snapshot's byte contribution to the R2 export
// byte quota: size_bytes when known (> 0), otherwise disk_gib << 30 with
// saturation at math.MaxInt64.
func snapshotQuotaBytes(sn *snapshotRow) int64 {
	if size := sn.pb.GetSizeBytes(); size > 0 {
		return size
	}
	diskGiB := sn.pb.GetResources().GetDiskGib()
	if diskGiB <= 0 {
		return 0
	}
	const maxGiB = math.MaxInt64 >> 30 // 8589934591
	if diskGiB > maxGiB {
		return math.MaxInt64
	}
	return diskGiB << 30
}

// checkExportQuotaTx enforces the new-organization R2 snapshot export count
// and byte caps inside ExportSnapshot's transaction. The caller must hold
// lockOrgExportQuotaTx before locking the snapshot row.
func (s *Service) checkExportQuotaTx(ctx context.Context, tx pgx.Tx, orgID string, sn *snapshotRow) error {
	if !s.exportQuotaEnabled() {
		return nil
	}
	q := s.NewOrgQuotas
	var createTime time.Time
	err := tx.QueryRow(ctx, "SELECT create_time FROM organizations WHERE organization_id = $1", orgID).Scan(&createTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound("organization")
	}
	if err != nil {
		return err
	}
	if s.now().Sub(createTime) >= q.Age {
		return nil
	}
	var count int
	var totalBytes int64
	err = tx.QueryRow(ctx, `SELECT COUNT(*),
			LEAST(COALESCE(SUM(CASE
				WHEN size_bytes > 0 THEN size_bytes::numeric
				WHEN disk_gib > 0 THEN CASE
					WHEN disk_gib > 8589934591 THEN 9223372036854775807::numeric
					ELSE disk_gib::numeric * 1073741824
				END
				ELSE 0
			END), 0), 9223372036854775807)::bigint
		FROM snapshots
		WHERE organization_id = $1 AND snapshot_id <> $2 AND export_state IN ($3, $4)`,
		orgID, sn.pb.GetSnapshotId(),
		int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING),
		int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)).Scan(&count, &totalBytes)
	if err != nil {
		return err
	}
	snapBytes := snapshotQuotaBytes(sn)
	countExceeded := q.MaxExportedSnapshots > 0 && count+1 > q.MaxExportedSnapshots
	bytesExceeded := q.MaxExportBytes > 0 && snapBytes > q.MaxExportBytes-totalBytes
	if !countExceeded && !bytesExceeded {
		return nil
	}
	s.Logger.WarnContext(ctx, "export_quota_exceeded",
		slog.String("organization_id", orgID),
		slog.String("snapshot_id", sn.pb.GetSnapshotId()),
		slog.Int("exported_count", count),
		slog.Int64("exported_bytes", totalBytes),
		slog.Int64("snapshot_bytes", snapBytes),
		slog.Int("max_snapshots", q.MaxExportedSnapshots),
		slog.Int64("max_bytes", q.MaxExportBytes))
	if countExceeded {
		return errNewOrgQuotaExceeded(fmt.Sprintf("new-organization snapshot export quota exceeded: at most %d exporting or exported snapshots are allowed", q.MaxExportedSnapshots))
	}
	return errNewOrgQuotaExceeded("new-organization snapshot export byte quota exceeded")
}

func utcDayStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

func saturatingAddInt64(a, b int64) int64 {
	if a < 0 {
		a = 0
	}
	if b <= 0 {
		return a
	}
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}

// readRelayEgressUsage returns the organization's create_time and a
// flush-consistent total of BILLING_METER_RELAY_EGRESS usage in windows
// starting at or after dayStart. Pending flush batches whose commit response
// was lost (or whose flush committed concurrently) are reconciled against
// usage_flush_receipts in the same SQL snapshot as usage_counters and
// usage_outbox so each batch is counted once.
func (s *Service) readRelayEgressUsage(ctx context.Context, q db.Querier, orgID string, now, dayStart, sqlCutoff time.Time, age time.Duration) (time.Time, int64, error) {
	snapReader, hasSnap := s.Usage.(pendingSnapshotReader)
	queryOnce := func() (ct time.Time, total int64, retry bool, qerr error) {
		var snap billing.PendingSnapshot
		pendingIDs := []string{}
		if hasSnap {
			snap = snapReader.PendingSnapshotSince(orgID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, dayStart)
			if len(snap.Pending) > 0 {
				pendingIDs = make([]string, len(snap.Pending))
				for i, b := range snap.Pending {
					pendingIDs[i] = b.BatchID
				}
			}
		}
		var counterBytes, outboxBytes int64
		var appliedBatchIDs []string
		err := q.QueryRow(ctx, `SELECT o.create_time,
				CASE WHEN o.create_time > $4 THEN
					(SELECT LEAST(COALESCE(SUM(quantity), 0), 9223372036854775807)::bigint
						FROM usage_counters
						WHERE organization_id = $1 AND meter = $2 AND window_start >= $3)
				ELSE 0 END,
				CASE WHEN o.create_time > $4 THEN
					(SELECT LEAST(COALESCE(SUM(quantity), 0), 9223372036854775807)::bigint
						FROM usage_outbox
						WHERE organization_id = $1 AND meter = $2 AND window_start >= $3)
				ELSE 0 END,
				CASE WHEN o.create_time > $4 AND cardinality($5::uuid[]) > 0 THEN
					(SELECT COALESCE(array_agg(batch_id::text), ARRAY[]::text[])
						FROM usage_flush_receipts
						WHERE batch_id = ANY($5::uuid[]))
				ELSE ARRAY[]::text[] END
			FROM organizations o
			WHERE o.organization_id = $1`,
			orgID, int16(ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS), dayStart, sqlCutoff, pendingIDs).Scan(&ct, &counterBytes, &outboxBytes, &appliedBatchIDs)
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, 0, false, errNotFound("organization")
		}
		if err != nil {
			return time.Time{}, 0, false, s.internal(ctx, "check relay egress quota", err)
		}
		if now.Sub(ct) >= age {
			return ct, 0, false, nil
		}
		if hasSnap && snapReader.SealSeq() != snap.SealSeq {
			// A concurrent flush sealed live counters while the SQL query ran,
			// so snap.Live could overlap with usage_counters. Retry to obtain
			// a flush-consistent reading.
			return time.Time{}, 0, true, nil
		}
		total = saturatingAddInt64(counterBytes, outboxBytes)
		if hasSnap {
			applied := make(map[string]struct{}, len(appliedBatchIDs))
			for _, id := range appliedBatchIDs {
				applied[id] = struct{}{}
			}
			for _, b := range snap.Pending {
				if _, ok := applied[b.BatchID]; ok {
					continue
				}
				total = saturatingAddInt64(total, b.Quantity)
			}
			total = saturatingAddInt64(total, snap.Live)
		} else if reader, ok := s.Usage.(pendingUsageReader); ok {
			total = saturatingAddInt64(total, reader.PendingQuantitySince(orgID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, dayStart))
		}
		return ct, total, false, nil
	}

	const maxLockFreeAttempts = 4
	for range maxLockFreeAttempts {
		ct, total, retry, qerr := queryOnce()
		if qerr != nil {
			return time.Time{}, 0, qerr
		}
		if !retry {
			return ct, total, nil
		}
	}
	var ct time.Time
	var total int64
	if err := snapReader.WithFlushLock(func() error {
		var retry bool
		var qerr error
		ct, total, retry, qerr = queryOnce()
		if qerr != nil {
			return qerr
		}
		if retry {
			return s.internal(ctx, "check relay egress quota", errors.New("unexpected concurrent flush while holding flush lock"))
		}
		return nil
	}); err != nil {
		return time.Time{}, 0, err
	}
	return ct, total, nil
}

// checkRelayEgressQuota verifies that orgID has remaining UTC-day relay egress
// quota. It returns the remaining byte allowance (> 0) for a new organization,
// or -1 when the organization is established or the quota is disabled.
func (s *Service) checkRelayEgressQuota(ctx context.Context, q db.Querier, orgID string) (int64, error) {
	quotas := s.NewOrgQuotas
	if quotas.Age <= 0 || quotas.DailyRelayEgressBytes <= 0 {
		return -1, nil
	}
	now := s.now()
	dayStart := utcDayStart(now)
	// Subtract a 1-second margin from the SQL cutoff so PostgreSQL's
	// microsecond timestamp comparison never skips the usage subqueries for an
	// organization near the Age boundary; Go performs the exact comparison.
	sqlCutoff := now.Add(-quotas.Age).Add(-time.Second)

	createTime, used, err := s.readRelayEgressUsage(ctx, q, orgID, now, dayStart, sqlCutoff, quotas.Age)
	if err != nil {
		return 0, err
	}
	if now.Sub(createTime) >= quotas.Age {
		return -1, nil
	}
	if used >= quotas.DailyRelayEgressBytes {
		s.Logger.WarnContext(ctx, "relay_egress_quota_exceeded",
			slog.String("organization_id", orgID),
			slog.Int64("used_bytes", used),
			slog.Int64("daily_limit_bytes", quotas.DailyRelayEgressBytes),
			slog.Time("day_start", dayStart))
		return 0, errRelayEgressQuotaExceeded()
	}
	return quotas.DailyRelayEgressBytes - used, nil
}
