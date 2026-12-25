// SPDX-License-Identifier: FSL-1.1-ALv2

// Package janitor runs the retention jobs of the control plane: expired
// nonces, device sessions and idempotency keys, device tombstones whose
// expiry passed, audit events older than 90 days, ended sandboxes older
// than 30 days that no longer reserve a macOS machine identifier,
// processed control events, usage outbox rows 35 days after accounts-api
// accepted them, expired flush receipts and R2 storage sample records
// after 1 day. The control event job runs only on the lease holder and
// deletes only events that the holder has processed.
//
// Every retention cutoff is an elapsed duration that the janitor computes in
// Go and binds as a parameter, so the database session time zone and daylight
// saving transitions never move a cutoff. Each job runs under its own
// deadline, so one stalled statement cannot block the later jobs.
package janitor

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// DefaultInterval is the interval of the retention jobs.
const DefaultInterval = time.Hour

// JobTimeout bounds one retention job, from the acquisition of a pool
// connection to the end of its statement. A job that exceeds it is logged and
// the pass continues with the next job.
const JobTimeout = 5 * time.Minute

// Retention periods. Each is an elapsed duration (24 hours per day), not a
// calendar interval, because a calendar day in a DST session time zone can be
// 23 or 25 hours.
const (
	auditEventRetention     = 90 * 24 * time.Hour
	endedSandboxRetention   = 30 * 24 * time.Hour
	reportedOutboxRetention = 35 * 24 * time.Hour
	storageSampleRetention  = 24 * time.Hour
)

// ControlCursor reports the delivery ID of the last control event that this
// instance processed as the lease holder. ok is false when the instance does
// not hold the lease or its cursor is not set; the janitor then deletes no
// control event, because an event that no holder processed must stay until a
// holder does. A nil ControlCursor behaves like one that always returns
// false.
type ControlCursor func() (id int64, ok bool)

// controlEventsJob deletes the control events that the lease holder has
// processed (delivery_id up to its cursor) and that are older than the
// retention of 1 hour. $1 is the time of the run and $2 the cursor.
const controlEventsJob = "DELETE FROM control_events WHERE create_time < $1::timestamptz - interval '1 hour' AND delivery_id <= $2"

// A sandbox record stays while it reserves a macOS machine identifier. Without
// a maximum lifetime, an ended sandbox reserves it only while the removal of
// its device is unconfirmed (end reasons DEVICE_REMOVED and
// ORGANIZATION_DELETED with a REMOVED device row). Keep this rule in step with
// placementDevices in the api package.
// $1 and $2 are the run time split into whole microseconds and a remainder;
// $3 is the end time cutoff.
const endedSandboxesJob = `DELETE FROM sandboxes WHERE end_time IS NOT NULL AND end_time < $3
	AND (machine_lineage IS NULL OR CASE WHEN no_max_ttl
		THEN NOT (COALESCE(end_reason, 0) IN (4, 5) AND EXISTS (SELECT 1 FROM devices d WHERE d.device_id = sandboxes.device_id AND d.state = 3))
		ELSE (max_deadline, max_deadline_ns_remainder) <= ($1, $2) END)`

// A create idempotency key expires at its exact instant, including the
// nanosecond remainder. $1 and $2 are the run time split into whole
// microseconds and a remainder.
const sandboxCreateKeysJob = "DELETE FROM sandbox_create_keys WHERE (expire_time, expire_time_ns_remainder) <= ($1, $2)"

type job struct {
	name string
	sql  string
	args []any
}

// jobs returns the retention jobs of a run at now in the order they run.
func jobs(now time.Time) []job {
	cutoff, cutoffRemainder := db.SplitTimestamp(now)
	return []job{
		{"consumed_nonces", "DELETE FROM consumed_nonces WHERE expire_time <= $1", []any{now}},
		{"device_sessions", "DELETE FROM device_sessions WHERE expire_time <= $1", []any{now}},
		// Lookups already treat an expired tombstone as absent; this deletes
		// it, also when its scheduled deletion was missed.
		{"device_tombstones", "DELETE FROM devices WHERE state = 3 /* REMOVED */ AND tombstone_expire_time <= $1", []any{now}},
		{"audit_events", "DELETE FROM audit_events WHERE create_time < $1", []any{now.Add(-auditEventRetention)}},
		// Only rows that accounts-api accepted; unreported rows stay until
		// they are reported, also for deleted organizations.
		{"usage_outbox", "DELETE FROM usage_outbox WHERE report_time < $1", []any{now.Add(-reportedOutboxRetention)}},
		// A sample record only guards the sampling of its own window.
		{"usage_storage_samples", "DELETE FROM usage_storage_samples WHERE window_start < $1", []any{now.Add(-storageSampleRetention)}},
		// Use the same elapsed duration as billing retries across time zone and DST changes.
		{"usage_flush_receipts", "DELETE FROM usage_flush_receipts WHERE create_time < $1", []any{now.Add(-billing.FlushReceiptRetention)}},
		{"sandbox_create_keys", sandboxCreateKeysJob, []any{cutoff, cutoffRemainder}},
		{"ended_sandboxes", endedSandboxesJob, []any{cutoff, cutoffRemainder, now.Add(-endedSandboxRetention)}},
	}
}

// execFunc runs one statement and reports the rows it affected. The pool is
// the production implementation; tests substitute a synthetic one.
type execFunc func(ctx context.Context, sql string, args ...any) (rowsAffected int64, err error)

func poolExec(d *db.DB) execFunc {
	return func(ctx context.Context, sql string, args ...any) (int64, error) {
		tag, err := d.Pool.Exec(ctx, sql, args...)
		if err != nil {
			return 0, err
		}
		return tag.RowsAffected(), nil
	}
}

// RunOnce runs every job once at now. The control event job runs only when
// cursor reports a processed cursor; the other jobs run on every instance.
// A job that exceeds JobTimeout is logged and the pass continues; a canceled
// ctx stops the dispatch of the remaining jobs.
func RunOnce(ctx context.Context, d *db.DB, logger *slog.Logger, now time.Time, cursor ControlCursor) {
	runOnce(ctx, poolExec(d), logger, now, cursor, JobTimeout)
}

func runOnce(ctx context.Context, exec execFunc, logger *slog.Logger, now time.Time, cursor ControlCursor, timeout time.Duration) {
	for _, j := range jobs(now) {
		if !run(ctx, exec, logger, timeout, j) {
			return
		}
	}
	if cursor == nil {
		return
	}
	// The jobs above ended normally; do not read the cursor once the worker
	// is canceled, because nothing is dispatched after that.
	if ctx.Err() != nil {
		return
	}
	id, ok := cursor()
	if !ok {
		return
	}
	run(ctx, exec, logger, timeout, job{"control_events", controlEventsJob, []any{now, id}})
}

// run executes one job under a fresh deadline derived from ctx. It reports
// false when ctx ended, so the caller stops dispatching later jobs.
func run(ctx context.Context, exec execFunc, logger *slog.Logger, timeout time.Duration, j job) bool {
	if ctx.Err() != nil {
		return false
	}
	jobCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	n, err := exec(jobCtx, j.sql, j.args...)
	switch {
	case err == nil:
		if n > 0 {
			logger.InfoContext(ctx, "janitor_job_deleted", slog.String("job", j.name), slog.Int64("rows", n))
		}
	case ctx.Err() == nil && errors.Is(jobCtx.Err(), context.DeadlineExceeded):
		logger.WarnContext(ctx, "janitor_job_timed_out", slog.String("job", j.name), slog.Duration("timeout", timeout), slog.Any("error", err))
	case ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)):
		// The worker context ended while the job ran: the error is the
		// shutdown itself, not a job failure, so it is not logged as one.
	default:
		logger.WarnContext(ctx, "janitor_job_failed", slog.String("job", j.name), slog.Any("error", err))
	}
	return ctx.Err() == nil
}

// Run runs the jobs every interval until ctx ends.
func Run(ctx context.Context, d *db.DB, logger *slog.Logger, now func() time.Time, interval time.Duration, cursor ControlCursor) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		RunOnce(ctx, d, logger, now(), cursor)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
