// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"io"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// TestMigrateBackfillsDevSessionProfileSnapshots upgrades a database that
// holds dev session requests from before the profile snapshot columns. A
// request whose profile still exists gets that profile's details. A request
// whose profile is gone, and a request of another kind, keep NULL. The
// backfill does not advance the change sequence or the watch transaction ID.
func TestMigrateBackfillsDevSessionProfileSnapshots(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// The snapshot migration is 00029. Version 27 is below it and below any
	// migration between them, so the test stays valid when another migration
	// takes the number 28.
	const beforeSnapshot = 27
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, beforeSnapshot))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	const (
		orgID       = "01900000-0000-7000-8000-000000000001"
		devProfile  = "01900000-0000-7000-8000-0000000000a1"
		jobProfile  = "01900000-0000-7000-8000-0000000000a2"
		goneProfile = "01900000-0000-7000-8000-0000000000a3"
		liveDev     = "01900000-0000-7000-8000-0000000000b1"
		goneDev     = "01900000-0000-7000-8000-0000000000b2"
		githubJob   = "01900000-0000-7000-8000-0000000000b3"
	)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", orgID)
	// Guest OS 2 is MACOS; the kind column holds WorkloadKind values.
	for _, p := range []struct {
		id, name, workspace string
		kind, guest         int16
	}{{devProfile, "mac-dev", "/Users/dev/work", 3, 2}, {jobProfile, "job", "", 1, 1}} {
		exec(`INSERT INTO runner_profiles (runner_profile_id, organization_id, name, workload_kind, workspace_path, guest_os, base_image,
			vcpu_count, memory_mib, disk_gib, network_mode, idle_ttl_ms, max_ttl_ms, priority, max_queue_wait_ms, warm_count, create_time, update_time)
			VALUES ($1, $2, $3, $4, $5, $6, 1, 2, 2048, 10, 2, 1, 1, 2, 1, 0, now(), now())`, p.id, orgID, p.name, p.kind, p.workspace, p.guest)
	}
	for _, r := range []struct {
		id, profile string
		kind        int16
	}{{liveDev, devProfile, 3}, {goneDev, goneProfile, 3}, {githubJob, jobProfile, 1}} {
		exec(`INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key, state, priority,
			queue_time, queue_deadline, create_time, update_time) VALUES ($1::uuid, $2, $3, $4, 1, $1::uuid::text, 4, 2, now(), now(), now(), now())`, r.id, orgID, r.profile, r.kind)
	}
	type change struct {
		seq  int64
		xact string
	}
	changes := func() map[string]change {
		t.Helper()
		rows, err := d.Pool.Query(ctx, "SELECT request_id::text, change_seq, watch_xact_id::text FROM requests")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]change{}
		for rows.Next() {
			var id string
			var c change
			if err := rows.Scan(&id, &c.seq, &c.xact); err != nil {
				t.Fatal(err)
			}
			out[id] = c
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// The pre-snapshot rows have no transaction ID before migration 9 only;
	// at version 27 the touch trigger set it.
	before := changes()

	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	for _, want := range []struct {
		id        string
		name      *string
		guest     *int16
		workspace *string
	}{
		{liveDev, ptr("mac-dev"), ptr(int16(2)), ptr("/Users/dev/work")},
		{goneDev, nil, nil, nil},
		{githubJob, nil, nil, nil},
	} {
		var name, workspace *string
		var guest *int16
		if err := d.Pool.QueryRow(ctx, "SELECT dev_profile_name, dev_guest_os, dev_workspace_path FROM requests WHERE request_id = $1", want.id).
			Scan(&name, &guest, &workspace); err != nil {
			t.Fatal(err)
		}
		if !equalPtr(name, want.name) || !equalPtr(guest, want.guest) || !equalPtr(workspace, want.workspace) {
			t.Errorf("request %s snapshot = %v %v %v, want %v %v %v", want.id, deref(name), deref(guest), deref(workspace), deref(want.name), deref(want.guest), deref(want.workspace))
		}
	}
	after := changes()
	for id, c := range before {
		if after[id] != c {
			t.Errorf("request %s change = %+v after the backfill, want %+v", id, after[id], c)
		}
	}
	// The touch trigger is enabled again.
	var enabled string
	if err := d.Pool.QueryRow(ctx, "SELECT tgenabled::text FROM pg_trigger WHERE tgname = 'requests_touch' AND tgrelid = 'requests'::regclass").Scan(&enabled); err != nil || enabled != "O" {
		t.Errorf("requests_touch tgenabled = %q (%v), want O", enabled, err)
	}
	exec("UPDATE requests SET label = 'x' WHERE request_id = $1", liveDev)
	if got := changes()[liveDev]; got == before[liveDev] {
		t.Errorf("a write after the migration kept the change %+v", got)
	}
}

func ptr[T any](v T) *T { return &v }

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}
