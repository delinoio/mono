// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"io"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// TestDevSessionPauseUpgrade upgrades a database with rows of the previous
// release, and writes with the statements of the previous release afterwards,
// as an instance does during a deployment or after a rollback.
func TestDevSessionPauseUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 33))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const org = "01900000-0000-7000-8000-000000000001"
	if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org); err != nil {
		t.Fatal(err)
	}
	oldWrite := func(name string) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, `INSERT INTO runner_profiles (runner_profile_id, organization_id, name, workload_kind, workspace_path, guest_os, base_image,
			vcpu_count, memory_mib, disk_gib, network_mode, idle_ttl_ms, max_ttl_ms, priority, max_queue_wait_ms, warm_count, create_time, update_time)
			VALUES (gen_random_uuid(), $1, $2, 3, '/work', 1, 1, 1, 1024, 10, 1, 1000, 604800000, 2, 1000, 0, now(), now())`, org, name); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Pool.Exec(ctx, `INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key, state, priority, queue_time, queue_deadline, create_time, update_time)
			VALUES (gen_random_uuid(), $1, gen_random_uuid(), 3, 1, $2, 3, 2, now(), now(), now(), now())`, org, name); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Pool.Exec(ctx, `INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state, idempotency_key, create_request, create_time, update_time)
			VALUES (gen_random_uuid(), $1, gen_random_uuid(), 3, 1, 5, gen_random_uuid(), '', now(), now())`, org); err != nil {
			t.Fatal(err)
		}
	}
	oldWrite("before")
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	oldWrite("after")
	// A 7-day maximum lifetime that an admin chose stays one: only the mark makes
	// the same stored value a placeholder.
	for query, want := range map[string]int{
		"SELECT count(*) FROM runner_profiles WHERE NOT no_max_ttl AND max_ttl_ms = 604800000":                                                                 2,
		"SELECT count(*) FROM requests WHERE pause_time IS NULL AND resume_queue_time IS NULL AND resume_queue_deadline IS NULL AND creation_priority IS NULL": 2,
		"SELECT count(*) FROM runners WHERE device_state IS NULL":                                                                                              2,
	} {
		var got int
		if err := d.Pool.QueryRow(ctx, query).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %d (%v), want %d", query, got, err, want)
		}
	}
	// Only DEV_SESSION profiles can have no maximum lifetime.
	if _, err := d.Pool.Exec(ctx, "UPDATE runner_profiles SET no_max_ttl = true"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE runner_profiles SET workload_kind = 1, workspace_path = ''"); err == nil {
		t.Error("a GITHUB_JOB profile without a maximum lifetime was accepted, want a CHECK violation")
	}
}
