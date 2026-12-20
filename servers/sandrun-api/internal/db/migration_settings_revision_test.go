// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"io"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// TestMigrateStartsSettingsRevisionAtOne upgrades a database that holds an
// organization from before the settings revision column. The organization
// gets revision 1, and a new organization starts at 1 as well.
func TestMigrateStartsSettingsRevisionAtOne(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// The revision migration is 00031. Version 27 is below it and below any
	// migration between them, so the test stays valid when another migration
	// takes a number below 31.
	const beforeRevision = 27
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, beforeRevision))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const (
		oldOrg = "01900000-0000-7000-8000-000000000001"
		newOrg = "01900000-0000-7000-8000-000000000002"
	)
	insert := func(id string) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", id); err != nil {
			t.Fatal(err)
		}
	}
	insert(oldOrg)
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	insert(newOrg)
	for _, id := range []string{oldOrg, newOrg} {
		var revision int64
		if err := d.Pool.QueryRow(ctx, "SELECT settings_revision FROM organizations WHERE organization_id = $1", id).Scan(&revision); err != nil {
			t.Fatal(err)
		}
		if revision != 1 {
			t.Errorf("organization %s settings_revision = %d, want 1", id, revision)
		}
	}
	if _, err := d.Pool.Exec(ctx, "UPDATE organizations SET settings_revision = 0 WHERE organization_id = $1", oldOrg); err == nil {
		t.Error("a settings_revision of 0 was accepted, want a CHECK violation")
	}
}
