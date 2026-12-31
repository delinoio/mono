// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"io"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestRunnerRequestDelegationUpgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURLAtVersion(t, 38))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const orgID = "01900000-0000-7000-8000-000000000001"
	const purgedID = "01900000-0000-7000-8000-000000000002"
	if _, err := d.Pool.Exec(ctx, `INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())`, orgID); err != nil {
		t.Fatal(err)
	}
	insertRequest := func(client string) string {
		t.Helper()
		var id string
		if err := d.Pool.QueryRow(ctx, `INSERT INTO requests (request_id, organization_id, runner_profile_id,
			kind, source, source_key, state, priority, queue_time, queue_deadline, create_time, update_time, session_client)
			VALUES (gen_random_uuid(), $1, gen_random_uuid(), 3, 1, gen_random_uuid()::text, 3, 2, now(), now(), now(), now(), $2)
			RETURNING request_id::text`, orgID, client).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertRunner := func(requestID any) string {
		t.Helper()
		var id string
		if err := d.Pool.QueryRow(ctx, `INSERT INTO runners (runner_id, organization_id, runner_profile_id,
			kind, guest_os, state, request_id, idempotency_key, create_request, create_time, update_time)
			VALUES (gen_random_uuid(), $1, gen_random_uuid(), 3, 1, 5, $2, gen_random_uuid(), '', now(), now())
			RETURNING runner_id::text`, orgID, requestID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	direct, delegated := insertRequest(""), insertRequest("test-service")
	directRunner, delegatedRunner, historicalOrphan := insertRunner(direct), insertRunner(delegated), insertRunner(purgedID)
	if err := d.Migrate(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}

	// These are binding statements from before the upgrade. They may still run
	// after the upgrade while older instances are serving.
	newDirect, newDelegated := insertRequest(""), insertRequest("test-service")
	newDirectRunner, newDelegatedRunner, unbound := insertRunner(newDirect), insertRunner(nil), insertRunner(nil)
	if _, err := d.Pool.Exec(ctx, `UPDATE runners SET request_id = $2 WHERE runner_id = $1`, newDelegatedRunner, newDelegated); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `DELETE FROM requests WHERE organization_id = $1`, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `UPDATE runners SET request_id = request_id WHERE organization_id = $1`, orgID); err != nil {
		t.Fatal(err)
	}
	for runnerID, want := range map[string]string{
		directRunner: "false", delegatedRunner: "true", historicalOrphan: "unknown",
		newDirectRunner: "false", newDelegatedRunner: "true", unbound: "unknown",
	} {
		var got string
		if err := d.Pool.QueryRow(ctx, `SELECT COALESCE(request_delegated::text, 'unknown') FROM runners WHERE runner_id = $1`, runnerID).Scan(&got); err != nil || got != want {
			t.Errorf("runner %s delegation = %q, %v, want %q", runnerID, got, err, want)
		}
	}
}
