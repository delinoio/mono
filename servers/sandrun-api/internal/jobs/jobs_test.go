// SPDX-License-Identifier: FSL-1.1-ALv2

package jobs_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/jobs"
)

func TestDailyContinuesAfterFailure(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	var ran []string
	d := &jobs.Daily{Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Jobs: []jobs.Job{
		{Name: "fails", Run: func(context.Context, time.Time) (int64, error) {
			ran = append(ran, "fails")
			return 0, errors.New("boom")
		}},
		{Name: "works", Run: func(context.Context, time.Time) (int64, error) { ran = append(ran, "works"); return 3, nil }},
	}}
	d.RunOnce(context.Background(), time.Now())
	if strings.Join(ran, ",") != "fails,works" {
		t.Fatalf("ran %v", ran)
	}
	if !strings.Contains(logs.String(), `"daily_job_failed"`) || !strings.Contains(logs.String(), `"rows":3`) {
		t.Fatalf("logs: %s", logs.String())
	}
}

func TestDailyRunOnceSkipsJobsOnCanceledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	d := &jobs.Daily{Logger: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), Jobs: []jobs.Job{
		{Name: "a", Run: func(context.Context, time.Time) (int64, error) { calls++; return 1, nil }},
		{Name: "b", Run: func(context.Context, time.Time) (int64, error) { calls++; return 1, nil }},
	}}
	d.RunOnce(ctx, time.Now())
	if calls != 0 {
		t.Fatalf("calls = %d, want 0", calls)
	}
}

func TestDailyRunOnceStopsAfterJobCancelsContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ran []string
	d := &jobs.Daily{Logger: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), Jobs: []jobs.Job{
		{Name: "first", Run: func(context.Context, time.Time) (int64, error) {
			ran = append(ran, "first")
			cancel()
			return 2, nil
		}},
		{Name: "second", Run: func(context.Context, time.Time) (int64, error) { ran = append(ran, "second"); return 1, nil }},
	}}
	d.RunOnce(ctx, time.Now())
	if strings.Join(ran, ",") != "first" {
		t.Fatalf("ran %v, want only first", ran)
	}
}

func TestDailyRunOnceLogsIndependentFailureDuringCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs bytes.Buffer
	var ran []string
	d := &jobs.Daily{Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Jobs: []jobs.Job{
		{Name: "fails", Run: func(context.Context, time.Time) (int64, error) {
			ran = append(ran, "fails")
			cancel()
			return 0, errors.New("disk full")
		}},
		{Name: "second", Run: func(context.Context, time.Time) (int64, error) { ran = append(ran, "second"); return 1, nil }},
	}}
	d.RunOnce(ctx, time.Now())
	if got := strings.Count(logs.String(), `"daily_job_failed"`); got != 1 {
		t.Fatalf("daily_job_failed logged %d times, want 1; logs: %s", got, logs.String())
	}
	if !strings.Contains(logs.String(), `"job":"fails"`) || !strings.Contains(logs.String(), "disk full") {
		t.Fatalf("logs lack the job or error: %s", logs.String())
	}
	if strings.Join(ran, ",") != "fails" {
		t.Fatalf("ran %v, want only fails", ran)
	}
}

func TestDailyRunOnceStaysSilentOnCancellationError(t *testing.T) {
	t.Parallel()
	for name, wrap := range map[string]func(error) error{
		"wrapped": func(err error) error { return fmt.Errorf("delete rows: %w", err) },
		"joined": func(err error) error {
			return errors.Join(err, fmt.Errorf("close rows: %w", err))
		},
		"wrapped join": func(err error) error {
			return fmt.Errorf("re-encrypt: %w", errors.Join(err))
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var logs bytes.Buffer
			d := &jobs.Daily{Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Jobs: []jobs.Job{
				{Name: "canceled", Run: func(ctx context.Context, _ time.Time) (int64, error) {
					cancel()
					return 0, wrap(ctx.Err())
				}},
			}}
			d.RunOnce(ctx, time.Now())
			if logs.Len() != 0 {
				t.Fatalf("a cancellation error must not be logged: %s", logs.String())
			}
		})
	}
}

func TestDailyRunOnceLogsFailureJoinedWithCancellationError(t *testing.T) {
	t.Parallel()
	for name, join := range map[string]func(ctxErr, failure error) error{
		"joined": func(ctxErr, failure error) error { return errors.Join(ctxErr, failure) },
		"wrapped join": func(ctxErr, failure error) error {
			return fmt.Errorf("delete rows: %w", errors.Join(failure, ctxErr))
		},
		"two wrap verbs": func(ctxErr, failure error) error { return fmt.Errorf("%w: %w", ctxErr, failure) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var logs bytes.Buffer
			var ran []string
			d := &jobs.Daily{Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Jobs: []jobs.Job{
				{Name: "fails", Run: func(ctx context.Context, _ time.Time) (int64, error) {
					ran = append(ran, "fails")
					cancel()
					return 0, join(ctx.Err(), errors.New("storage failure"))
				}},
				{Name: "second", Run: func(context.Context, time.Time) (int64, error) { ran = append(ran, "second"); return 1, nil }},
			}}
			d.RunOnce(ctx, time.Now())
			if got := strings.Count(logs.String(), `"daily_job_failed"`); got != 1 {
				t.Fatalf("daily_job_failed logged %d times, want 1; logs: %s", got, logs.String())
			}
			if !strings.Contains(logs.String(), `"job":"fails"`) || !strings.Contains(logs.String(), "storage failure") {
				t.Fatalf("logs lack the job or error: %s", logs.String())
			}
			if strings.Join(ran, ",") != "fails" {
				t.Fatalf("ran %v, want only fails", ran)
			}
		})
	}
}

func TestDailyRunReturnsContextError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	d := &jobs.Daily{Logger: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), Jobs: []jobs.Job{
		{Name: "a", Run: func(context.Context, time.Time) (int64, error) { calls++; return 0, nil }},
	}}
	if err := d.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if calls != 0 {
		t.Fatalf("calls = %d, want 0", calls)
	}
}

func TestAuditRetention(t *testing.T) {
	t.Parallel()
	d := dbtest.New(t)
	ctx := context.Background()
	now := time.Now().UTC()
	insert := func(age time.Duration) string {
		id, _ := uuidv7.NewString()
		org, _ := uuidv7.NewString()
		if _, err := d.Pool.Exec(ctx, `INSERT INTO audit_events (audit_event_id, organization_id, action, actor_user_id, target_kind, target_id, subject_user_id, rpc_id, create_time)
			VALUES ($1, $2, 1, 'u', 1, $3, '', 'r', $4)`, id, org, org, now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := insert(91 * 24 * time.Hour)
	recent := insert(89 * 24 * time.Hour)
	n, err := jobs.AuditRetention(d).Run(ctx, now)
	if err != nil || n != 1 {
		t.Fatalf("deleted %d, %v", n, err)
	}
	var left []string
	rows, err := d.Pool.Query(ctx, "SELECT audit_event_id::text FROM audit_events")
	if err != nil {
		t.Fatalf("query audit retention survivors: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan audit retention survivor: %v", err)
		}
		left = append(left, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit retention survivors: %v", err)
	}
	if len(left) != 1 || left[0] != recent || left[0] == old {
		t.Fatalf("left %v", left)
	}
}

// TestAuditRetentionUsesElapsedHoursInSessionTimeZone runs the job on UTC and
// America/Denver sessions at a spring-forward and a fall-back run time. The
// cutoff must be 2160 elapsed hours before the run time in both zones, not 90
// calendar days in the session time zone, which is 2159 or 2161 hours here.
func TestAuditRetentionUsesElapsedHoursInSessionTimeZone(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"UTC", "America/Denver"} {
		for _, tc := range []struct {
			name string
			now  time.Time
		}{
			{"spring forward", time.Date(2026, 3, 10, 16, 0, 0, 0, time.UTC)},
			{"fall back", time.Date(2026, 11, 3, 16, 0, 0, 0, time.UTC)},
		} {
			t.Run(zone+" "+tc.name, func(t *testing.T) {
				url := dbtest.NewURL(t)
				sep := "?"
				if strings.Contains(url, "?") {
					sep = "&"
				}
				ctx := context.Background()
				d, err := db.Open(ctx, url+sep+"timezone="+zone)
				if err != nil {
					t.Fatalf("open test database: %v", err)
				}
				t.Cleanup(d.Close)
				var got string
				if err := d.Pool.QueryRow(ctx, "SHOW TIME ZONE").Scan(&got); err != nil || got != zone {
					t.Fatalf("session time zone = %q, %v, want %q", got, err, zone)
				}

				cutoff := tc.now.Add(-2160 * time.Hour)
				rows := []struct {
					name string
					at   time.Time
					kept bool
				}{
					{"before", cutoff.Add(-time.Second), false},
					{"at the cutoff", cutoff, true},
					{"after", cutoff.Add(time.Second), true},
					{"one hour before", cutoff.Add(-time.Hour), false},
					{"one hour after", cutoff.Add(time.Hour), true},
					{"fresh", tc.now, true},
				}
				ids := make([]string, len(rows))
				for i, r := range rows {
					id, _ := uuidv7.NewString()
					org, _ := uuidv7.NewString()
					if _, err := d.Pool.Exec(ctx, `INSERT INTO audit_events (audit_event_id, organization_id, action, actor_user_id, target_kind, target_id, subject_user_id, rpc_id, create_time)
						VALUES ($1, $2, 1, 'u', 1, $3, '', 'r', $4)`, id, org, org, r.at); err != nil {
						t.Fatal(err)
					}
					ids[i] = id
				}
				n, err := jobs.AuditRetention(d).Run(ctx, tc.now)
				if err != nil || n != 2 {
					t.Fatalf("deleted %d, %v, want 2", n, err)
				}
				for i, r := range rows {
					var present bool
					if err := d.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM audit_events WHERE audit_event_id = $1)", ids[i]).Scan(&present); err != nil {
						t.Fatal(err)
					}
					if present != r.kept {
						t.Errorf("%s: present = %v, want %v", r.name, present, r.kept)
					}
				}
			})
		}
	}
}
