// SPDX-License-Identifier: FSL-1.1-ALv2

// Package jobs runs the daily jobs of the lease holder: retention deletes
// (audit events after 90 days in this layer; ended requests and runners after
// 30 days and webhook delivery IDs after 7 days in later layers) and other
// periodic maintenance such as the re-encryption of sealed values after a key
// rotation (see package secrets). The owning contract is the Storage section
// of docs/servers-sandrun-api-foundation.md.
//
// Later layers register jobs with app.Registry.AddDailyJob. Daily is one
// lease component, so the jobs run only on the lease holder: once when the
// instance acquires the lease and then every 24 hours.
package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// DefaultInterval is the interval of the daily jobs.
const DefaultInterval = 24 * time.Hour

// Job is one daily job. Run returns the number of changed rows for the log
// record. A job must be idempotent: it runs again after every lease
// acquisition.
type Job struct {
	// Name is the stable job name in log records.
	Name string
	Run  func(ctx context.Context, now time.Time) (int64, error)
}

// SQLJob returns a job that runs one statement with the run time as $1, for
// example a retention delete.
func SQLJob(d *db.DB, name, sql string) Job {
	return Job{Name: name, Run: func(ctx context.Context, now time.Time) (int64, error) {
		tag, err := d.Pool.Exec(ctx, sql, now)
		if err != nil {
			return 0, err
		}
		return tag.RowsAffected(), nil
	}}
}

// auditRetentionSQL deletes the audit events older than 90 days. The cutoff
// is 2160 elapsed hours, not an interval of 90 days, because PostgreSQL
// subtracts an interval of days on the calendar of the session time zone. In
// a zone with a daylight-saving transition, that makes the cutoff an hour
// early or late. An interval of hours gives the same cutoff in every session
// time zone.
const auditRetentionSQL = "DELETE FROM audit_events WHERE create_time < $1::timestamptz - interval '2160 hours'"

// AuditRetention deletes audit events older than 90 days (2160 elapsed
// hours), also those of deleted organizations.
func AuditRetention(d *db.DB) Job {
	return SQLJob(d, "audit_events", auditRetentionSQL)
}

// Daily is the lease component that runs the jobs.
type Daily struct {
	Logger   *slog.Logger
	Now      func() time.Time
	Interval time.Duration
	Jobs     []Job
}

// Name returns the component name.
func (d *Daily) Name() string { return "daily_jobs" }

// RunOnce runs every job once at now. A failed job is logged and does not
// stop the others. A pass stops starting jobs once ctx ends, so a shutdown
// does not dispatch the remaining jobs. A job error that holds only the
// context error of the ended ctx is the shutdown and is not logged; any other
// error is logged, also when it coincides with the shutdown.
func (d *Daily) RunOnce(ctx context.Context, now time.Time) {
	for _, j := range d.Jobs {
		if ctx.Err() != nil {
			return
		}
		n, err := j.Run(ctx, now)
		if err != nil {
			// A job that stops because ctx ended returns the context error: that
			// is the shutdown, not a failure, so it stays silent. Any other
			// error is an independent failure that can coincide with the
			// shutdown, also joined with the context error, so it is still
			// logged once.
			if ctx.Err() != nil && onlyContextError(err, ctx.Err()) {
				return
			}
			d.Logger.WarnContext(ctx, "daily_job_failed", slog.String("job", j.Name), slog.Any("error", err))
			if ctx.Err() != nil {
				return
			}
			continue
		}
		if n > 0 {
			d.Logger.InfoContext(ctx, "daily_job_done", slog.String("job", j.Name), slog.Int64("rows", n))
		}
	}
}

// onlyContextError reports whether every branch of the error tree of err ends
// in ctxErr. errors.Is alone also matches a joined error that holds an
// independent failure beside the context error.
func onlyContextError(err, ctxErr error) bool {
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		if children := wrapped.Unwrap(); len(children) > 0 {
			for _, child := range children {
				if !onlyContextError(child, ctxErr) {
					return false
				}
			}
			return true
		}
	case interface{ Unwrap() error }:
		if child := wrapped.Unwrap(); child != nil {
			return onlyContextError(child, ctxErr)
		}
	}
	return errors.Is(err, ctxErr)
}

// Run runs the jobs at once and then every interval until ctx ends.
func (d *Daily) Run(ctx context.Context) error {
	interval := d.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		d.RunOnce(ctx, now().UTC())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}
