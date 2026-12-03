// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"testing"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestSandboxCreateKeyNanosecondMigrationBackfill checks that migration 0025
// copies the creation nanosecond remainder of the bound sandbox into the
// existing key's expiry remainder, and keeps remainder 0 for a key without
// a sandbox row.
func TestSandboxCreateKeyNanosecondMigrationBackfill(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 24))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	org := "018f0000-0000-7000-8000-000000000011"
	device := "018f0000-0000-7000-8000-0000000000b2"
	bound := "018f0000-0000-7000-8000-0000000000d3"
	orphan := "018f0000-0000-7000-8000-0000000000d4"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org)
	exec(`INSERT INTO devices (device_id, organization_id, public_key, name, host_os, arch, agent_version, state, create_time)
		VALUES ($1, $2, '\x00', 'host', 2, 2, '1.0.0', 1, now())`, device, org)
	exec(`INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, idle_deadline, max_deadline, created_by_kind, created_by_id, create_time, create_time_ns_remainder)
		VALUES ($1, $2, $3, 1, 1, 512, 1, 2, 2, 2, 1, 90000, 3600000, now(), now(), 1, 'alice', now(), 321)`, bound, org, device)
	exec(`INSERT INTO sandbox_create_keys (organization_id, idempotency_key, request_sha256, sandbox_id, expire_time)
		VALUES ($1, '018f0000-0000-7000-8000-0000000000f1', '\x00', $2, now()), ($1, '018f0000-0000-7000-8000-0000000000f2', '\x00', $3, now())`, org, bound, orphan)
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int16{"018f0000-0000-7000-8000-0000000000f1": 321, "018f0000-0000-7000-8000-0000000000f2": 0} {
		var got int16
		if err := d.Pool.QueryRow(ctx, "SELECT expire_time_ns_remainder FROM sandbox_create_keys WHERE idempotency_key = $1", key).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("expire_time_ns_remainder of %s = %d, want %d", key, got, want)
		}
	}
}
