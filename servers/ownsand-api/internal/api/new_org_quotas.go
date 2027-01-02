// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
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

// orgRelayEgressDay tracks one new organization's in-flight and locally
// recorded relay egress bytes for one UTC day on this instance.
//
// Invariant: every local relay egress write increments recorded before calling
// s.Usage.Add for the same bytes, so any authoritative DB+Recorder read total
// satisfies total <= external + recorded and externalOffset = max(externalOffset, total-recorded)
// never double-counts local writes while remaining at least total.
type orgRelayEgressDay struct {
	externalOffset int64
	recorded       int64
	reserved       int64
}

func (d *orgRelayEgressDay) effectiveUsed() int64 {
	return saturatingAddInt64(saturatingAddInt64(d.externalOffset, d.recorded), d.reserved)
}

type orgRelayEgressKey struct {
	orgID    string
	dayStart int64 // UTC day start in Unix seconds
}

// relayEgressTracker coordinates per-organization UTC-day relay egress budgets
// across concurrent relay calls on this instance. Its zero value is ready to
// use.
type relayEgressTracker struct {
	mu      sync.Mutex
	days    map[orgRelayEgressKey]*orgRelayEgressDay
	lastDay int64
}

func (t *relayEgressTracker) getOrCreateLocked(orgID string, dayUnix int64) *orgRelayEgressDay {
	if t.days == nil {
		t.days = make(map[orgRelayEgressKey]*orgRelayEgressDay)
	}
	if dayUnix > t.lastDay {
		t.lastDay = dayUnix
		for k, d := range t.days {
			if k.dayStart < dayUnix && d.reserved == 0 {
				delete(t.days, k)
			}
		}
	}
	k := orgRelayEgressKey{orgID: orgID, dayStart: dayUnix}
	d := t.days[k]
	if d == nil {
		d = &orgRelayEgressDay{}
		t.days[k] = d
	}
	return d
}

func (t *relayEgressTracker) releaseLocked(orgID string, dayUnix, n int64) {
	if n <= 0 || t.days == nil {
		return
	}
	k := orgRelayEgressKey{orgID: orgID, dayStart: dayUnix}
	d := t.days[k]
	if d == nil {
		return
	}
	if n >= d.reserved {
		d.reserved = 0
	} else {
		d.reserved -= n
	}
	if k.dayStart < t.lastDay && d.reserved == 0 {
		delete(t.days, k)
	}
}

func (t *relayEgressTracker) syncAndCheck(orgID string, dayStart time.Time, limit, dbAndPending int64) (int64, bool) {
	dayUnix := dayStart.UTC().Unix()
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.getOrCreateLocked(orgID, dayUnix)
	if ext := dbAndPending - d.recorded; ext > d.externalOffset {
		d.externalOffset = ext
	}
	used := d.effectiveUsed()
	return used, used < limit
}

func (t *relayEgressTracker) tryReserve(orgID string, dayStart time.Time, limit, n int64) (int64, bool) {
	dayUnix := dayStart.UTC().Unix()
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.getOrCreateLocked(orgID, dayUnix)
	used := d.effectiveUsed()
	if used >= limit || (n > 0 && n > limit-used) {
		return used, false
	}
	if n > 0 {
		d.reserved = saturatingAddInt64(d.reserved, n)
	}
	return used, true
}

func (t *relayEgressTracker) releaseReservation(orgID string, dayStart time.Time, n int64) {
	if n <= 0 {
		return
	}
	dayUnix := dayStart.UTC().Unix()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.releaseLocked(orgID, dayUnix, n)
}

func (t *relayEgressTracker) commitSingle(orgID string, reserveDay time.Time, reserved int64, at time.Time, actual int64) {
	reserveUnix := reserveDay.UTC().Unix()
	writeUnix := utcDayStart(at).Unix()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.releaseLocked(orgID, reserveUnix, reserved)
	if actual > 0 {
		d := t.getOrCreateLocked(orgID, writeUnix)
		d.recorded = saturatingAddInt64(d.recorded, actual)
	}
}

func (t *relayEgressTracker) commitWrites(orgID string, reserveDay time.Time, reserved int64, writes []relay.WireWrite) {
	reserveUnix := reserveDay.UTC().Unix()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.releaseLocked(orgID, reserveUnix, reserved)
	for _, w := range writes {
		if w.Bytes <= 0 {
			continue
		}
		d := t.getOrCreateLocked(orgID, utcDayStart(w.At).Unix())
		d.recorded = saturatingAddInt64(d.recorded, w.Bytes)
	}
}

func (t *relayEgressTracker) recordIfTracked(orgID string, at time.Time, n int64) {
	if n <= 0 {
		return
	}
	k := orgRelayEgressKey{orgID: orgID, dayStart: utcDayStart(at).Unix()}
	t.mu.Lock()
	defer t.mu.Unlock()
	if d := t.days[k]; d != nil {
		d.recorded = saturatingAddInt64(d.recorded, n)
	}
}

// relayEgressBudget is the per-call handle to an organization's shared
// UTC-day relay egress quota. A nil handle means the organization is
// established or the quota is disabled.
type relayEgressBudget struct {
	s          *Service
	orgID      string
	createTime time.Time
}

func (b *relayEgressBudget) reserve(n int64) (dayStart time.Time, used int64, limit int64, ok bool) {
	if b == nil {
		return time.Time{}, 0, 0, true
	}
	quotas := b.s.NewOrgQuotas
	if quotas.Age <= 0 || quotas.DailyRelayEgressBytes <= 0 {
		return time.Time{}, 0, 0, true
	}
	now := b.s.now()
	if now.Sub(b.createTime) >= quotas.Age {
		return time.Time{}, 0, 0, true
	}
	dayStart = utcDayStart(now)
	used, ok = b.s.relayEgress.tryReserve(b.orgID, dayStart, quotas.DailyRelayEgressBytes, n)
	return dayStart, used, quotas.DailyRelayEgressBytes, ok
}

func (b *relayEgressBudget) release(dayStart time.Time, n int64) {
	if b == nil || dayStart.IsZero() || n <= 0 {
		return
	}
	b.s.relayEgress.releaseReservation(b.orgID, dayStart, n)
}

func (b *relayEgressBudget) commit(dayStart time.Time, reserved int64, at time.Time, actual int64) {
	if b == nil || dayStart.IsZero() {
		return
	}
	b.s.relayEgress.commitSingle(b.orgID, dayStart, reserved, at, actual)
}

func (b *relayEgressBudget) commitWrites(dayStart time.Time, reserved int64, writes []relay.WireWrite) {
	if b == nil || dayStart.IsZero() {
		return
	}
	b.s.relayEgress.commitWrites(b.orgID, dayStart, reserved, writes)
}

// checkRelayEgressQuota verifies that orgID has remaining UTC-day relay egress
// quota and synchronizes the organization's shared daily egress tracker. It
// returns a shared budget handle for a new organization, or nil when the
// organization is established or the quota is disabled.
func (s *Service) checkRelayEgressQuota(ctx context.Context, q db.Querier, orgID string) (*relayEgressBudget, error) {
	quotas := s.NewOrgQuotas
	if quotas.Age <= 0 || quotas.DailyRelayEgressBytes <= 0 {
		return nil, nil
	}
	now := s.now()
	dayStart := utcDayStart(now)
	// Subtract a 1-second margin from the SQL cutoff so PostgreSQL's
	// microsecond timestamp comparison never skips the usage subqueries for an
	// organization near the Age boundary; Go performs the exact comparison.
	sqlCutoff := now.Add(-quotas.Age).Add(-time.Second)

	createTime, dbAndPending, err := s.readRelayEgressUsage(ctx, q, orgID, now, dayStart, sqlCutoff, quotas.Age)
	if err != nil {
		return nil, err
	}
	if now.Sub(createTime) >= quotas.Age {
		return nil, nil
	}
	used, ok := s.relayEgress.syncAndCheck(orgID, dayStart, quotas.DailyRelayEgressBytes, dbAndPending)
	if !ok {
		s.Logger.WarnContext(ctx, "relay_egress_quota_exceeded",
			slog.String("organization_id", orgID),
			slog.Int64("used_bytes", used),
			slog.Int64("daily_limit_bytes", quotas.DailyRelayEgressBytes),
			slog.Time("day_start", dayStart))
		return nil, errRelayEgressQuotaExceeded()
	}
	return &relayEgressBudget{s: s, orgID: orgID, createTime: createTime}, nil
}
