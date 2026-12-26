// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// TestRetireClaudeCodeMigration checks that the migration turns off the warm
// runners of Claude Code profiles and leaves the profiles of the other vendors.
func TestRetireClaudeCodeMigration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	const beforeMigration = 34
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, beforeMigration))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	const orgID = "01900000-0000-7000-8000-000000000001"
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", orgID)
	// sandrunv1.AgentVendor values.
	const vendorClaudeCode, vendorCursor = 1, 2
	type row struct {
		profileID, integrationID string
		vendor, warm, want       int
		revision                 string
	}
	rows := map[string]*row{
		"claude-warm": {profileID: "01900000-0000-7000-8000-0000000000a1", integrationID: "01900000-0000-7000-8000-0000000000b1", vendor: vendorClaudeCode, warm: 2},
		"claude-cold": {profileID: "01900000-0000-7000-8000-0000000000a2", integrationID: "01900000-0000-7000-8000-0000000000b2", vendor: vendorClaudeCode},
		"cursor-warm": {profileID: "01900000-0000-7000-8000-0000000000a3", integrationID: "01900000-0000-7000-8000-0000000000b3", vendor: vendorCursor, warm: 3, want: 3},
	}
	read := func(id string) (warm int, revision string) {
		t.Helper()
		if err := d.Pool.QueryRow(ctx, "SELECT warm_count, warm_revision::text FROM runner_profiles WHERE runner_profile_id = $1", id).Scan(&warm, &revision); err != nil {
			t.Fatal(err)
		}
		return warm, revision
	}
	for name, r := range rows {
		exec(`INSERT INTO agent_integrations (agent_integration_id, organization_id, vendor, name, pool_name, outpost_name, create_time, update_time)
			VALUES ($1, $2, $3, $4, '', '', now(), now())`, r.integrationID, orgID, r.vendor, name)
		exec(`INSERT INTO runner_profiles (runner_profile_id, organization_id, name, workload_kind, agent_integration_id, workspace_path, guest_os, base_image,
			vcpu_count, memory_mib, disk_gib, network_mode, idle_ttl_ms, max_ttl_ms, priority, max_queue_wait_ms, warm_count, create_time, update_time)
			VALUES ($1, $2, $3, 2, $4, '', 1, 1, 2, 2048, 10, 2, 3600000, 3600000, 2, 600000, $5, now(), now())`, r.profileID, orgID, name, r.integrationID, r.warm)
		_, r.revision = read(r.profileID)
	}
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	for name, r := range rows {
		warm, revision := read(r.profileID)
		if warm != r.want {
			t.Errorf("%s: warm_count = %d, want %d", name, warm, r.want)
		}
		// A changed revision stops a warm fill that is already in progress.
		if changed := revision != r.revision; changed != (r.warm != r.want) {
			t.Errorf("%s: warm revision changed = %t", name, changed)
		}
	}
}
