// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"testing"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestExportOwnerDeviceMigrationBackfill checks that migration 0024 names the
// original device as the export owner device of a row that has an owner
// channel, and leaves the column NULL for rows without one.
func TestExportOwnerDeviceMigrationBackfill(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 23))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	org := "018f0000-0000-7000-8000-000000000001"
	device := "018f0000-0000-7000-8000-0000000000b1"
	channel := "018f0000-0000-7000-8000-0000000000c1"
	if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org); err != nil {
		t.Fatal(err)
	}
	insert := func(id string, channelID *string) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, `INSERT INTO snapshots (snapshot_id, organization_id, source_sandbox_id, device_id, state, export_state, guest_os, host_os, arch,
			vcpu_count, memory_mib, disk_gib, network_mode, created_by_kind, created_by_id, create_time, export_channel_id)
			VALUES ($1, $2, $1, $3, 2, 3, 1, 1, 1, 1, 1024, 10, 1, 1, 'u', now(), $4)`, id, org, device, channelID); err != nil {
			t.Fatal(err)
		}
	}
	owned, unowned := "018f0000-0000-7000-8000-0000000000d1", "018f0000-0000-7000-8000-0000000000d2"
	insert(owned, &channel)
	insert(unowned, nil)
	if err := d.Migrate(ctx, testenv.Discard()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{owned: device, unowned: ""} {
		var got string
		if err := d.Pool.QueryRow(ctx, "SELECT COALESCE(export_device_id::text, '') FROM snapshots WHERE snapshot_id = $1", id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("export_device_id of %s = %q, want %q", id, got, want)
		}
	}
}
