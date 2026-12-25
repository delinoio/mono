// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"io"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestAuditActorClientIDUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 32))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)

	// A rolled-back instance writes the same columns as a pre-upgrade one.
	oldWrite := func() {
		t.Helper()
		_, err := d.Pool.Exec(ctx, `INSERT INTO audit_events
			(audit_event_id, organization_id, action, actor_user_id, target_kind, target_id, subject_user_id, rpc_id, create_time)
			VALUES (gen_random_uuid(), gen_random_uuid(), 1, 'alice', 1, 'org', '', 'rpc', now())`)
		if err != nil {
			t.Fatal(err)
		}
	}
	oldWrite()
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	oldWrite()
	var count int
	if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE actor_user_id='alice' AND actor_client_id IS NULL").Scan(&count); err != nil || count != 2 {
		t.Fatalf("legacy audit events without a client = %d, want 2, error = %v", count, err)
	}
}
