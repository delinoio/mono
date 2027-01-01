// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// TestRequestQueueOrderTimeUpgrade upgrades a database with open requests of
// the previous release, including a queued resume and an accepted resume. The
// backfill stores the resume time for those rows without a change sequence
// change, and a later write of the previous release leaves the nullable column
// unset.
func TestRequestQueueOrderTimeUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 39))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const org = "01900000-0000-7000-8000-000000000001"
	if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org); err != nil {
		t.Fatal(err)
	}
	queueTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	resume1 := queueTime.Add(time.Hour)
	resume2 := queueTime.Add(2 * time.Hour)
	oldWrite := func(name string, state int16, resume *time.Time) {
		t.Helper()
		var resumeValue any
		if resume != nil {
			resumeValue = *resume
		}
		if _, err := d.Pool.Exec(ctx, `INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
			state, priority, queue_time, queue_deadline, resume_queue_time, resume_queue_deadline, create_time, update_time)
			VALUES (gen_random_uuid(), $1, gen_random_uuid(), 3, 1, $2, $3, 2, $4, $4, $5, $5, $4, $4)`,
			org, name, state, queueTime, resumeValue); err != nil {
			t.Fatal(err)
		}
	}
	oldWrite("queued", 1, nil)
	oldWrite("resuming", 11, &resume1)
	oldWrite("resume-queued", 10, &resume2)
	oldWrite("running", 3, nil)
	var beforeSeq int64
	if err := d.Pool.QueryRow(ctx, "SELECT change_seq FROM requests WHERE source_key = 'resume-queued'").Scan(&beforeSeq); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	// The previous release writes without the new column.
	oldWrite("old-writer", 1, nil)
	// The previous release resumes a row whose queue_order_time is already
	// non-null, without setting queue_order_time. It then clears the resume
	// fields when the resume starts.
	resume3 := queueTime.Add(3 * time.Hour)
	resumeUpdate := func(state int16, resume *time.Time) int64 {
		t.Helper()
		var resumeValue any
		if resume != nil {
			resumeValue = *resume
		}
		ct, err := d.Pool.Exec(ctx, `UPDATE requests SET state = $1, resume_queue_time = $2, resume_queue_deadline = $2, update_time = $3
			WHERE source_key = 'queued' AND queue_order_time IS NOT NULL`, state, resumeValue, resume3)
		if err != nil {
			t.Fatal(err)
		}
		return ct.RowsAffected()
	}
	if n := resumeUpdate(10, &resume3); n != 1 {
		t.Fatalf("resume update changed %d rows, want 1", n)
	}
	check := func(key string, want *time.Time) {
		t.Helper()
		var got *time.Time
		var seq int64
		if err := d.Pool.QueryRow(ctx, "SELECT queue_order_time, change_seq FROM requests WHERE source_key = $1", key).Scan(&got, &seq); err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (want == nil) || got != nil && !got.Equal(*want) {
			t.Errorf("%s: queue_order_time = %v, want %v", key, got, want)
		}
		if key == "resume-queued" && seq != beforeSeq {
			t.Errorf("resume-queued: change_seq = %d, want %d", seq, beforeSeq)
		}
	}
	check("queued", &resume3)
	if n := resumeUpdate(3, nil); n != 1 {
		t.Fatalf("clear resume update changed %d rows, want 1", n)
	}
	check("queued", &resume3)
	for _, tc := range []struct {
		key  string
		want *time.Time
	}{
		{key: "resuming", want: &resume1},
		{key: "resume-queued", want: &resume2},
		{key: "running", want: &queueTime},
		{key: "old-writer", want: &queueTime},
	} {
		check(tc.key, tc.want)
	}
}
