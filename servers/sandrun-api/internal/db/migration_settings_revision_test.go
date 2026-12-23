// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// TestMigrateStartsSettingsRevisionAtOne upgrades a database that holds an
// organization from before the settings revision column. The organization
// gets revision 1, and a new organization starts at 1 as well.
func TestMigrateStartsSettingsRevisionAtOne(t *testing.T) {
	t.Parallel()
	// The revision migration is 00031. Version 27 is below it and below any
	// migration between them, so the test stays valid when another migration
	// takes a number below 31.
	const beforeRevision = 27
	d, err := dbtest.OpenWithin(t.Context(), dbtest.NewURLAtVersion(t, beforeRevision), dbtest.OpenTimeout)
	if err != nil {
		t.Fatalf("open version-%d fixture pool: %v", beforeRevision, err)
	}
	t.Cleanup(d.Close)
	const (
		oldOrg = "01900000-0000-7000-8000-000000000001"
		newOrg = "01900000-0000-7000-8000-000000000002"
	)
	insert := func(id string) {
		t.Helper()
		withinStage(t, "insert organization "+id, func(ctx context.Context) error {
			_, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", id)
			return err
		})
	}
	insert(oldOrg)
	withinStage(t, "Migrate()", func(ctx context.Context) error {
		return d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	})
	insert(newOrg)
	for _, id := range []string{oldOrg, newOrg} {
		var revision int64
		withinStage(t, "read settings_revision of organization "+id, func(ctx context.Context) error {
			return d.Pool.QueryRow(ctx, "SELECT settings_revision FROM organizations WHERE organization_id = $1", id).Scan(&revision)
		})
		if revision != 1 {
			t.Errorf("organization %s settings_revision = %d, want 1", id, revision)
		}
	}
	withinStage(t, "write a settings_revision of 0", func(ctx context.Context) error {
		_, err := d.Pool.Exec(ctx, "UPDATE organizations SET settings_revision = 0 WHERE organization_id = $1", oldOrg)
		if err == nil {
			t.Error("a settings_revision of 0 was accepted, want a CHECK violation")
		} else if ctx.Err() != nil {
			// A timeout is not the rejection that this test expects.
			return err
		}
		return nil
	})
}
