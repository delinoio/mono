// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// TestGitHubSurplusLegacyCompletionTrim runs the completion upsert of the
// release before migration 00020 and the current rename-only upsert against
// the migrated schema, as instances of both releases do during a deployment or
// after a rollback.
func TestGitHubSurplusLegacyCompletionTrim(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := db.Open(ctx, dbtest.NewURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	const (
		org     = "01900000-0000-7000-8000-000000000001"
		inst    = "01900000-0000-7000-8000-000000000002"
		profile = "01900000-0000-7000-8000-000000000003"
	)
	if _, err := d.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', now())", org); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO github_installations (installation_id, organization_id, github_installation_id, github_account_login,
		github_account_id, state, github_runner_group_id, runner_group_name, linked_by_user_id, create_time, update_time)
		VALUES ($1, $2, 1, 'acme', 1, 1, 1, 'Default', 'alice', now(), now())`, inst, org); err != nil {
		t.Fatal(err)
	}
	// The statements of the release before migration 00020 and of the current
	// rename-only writer (scheduleSurplusCheck with trimSurplus false).
	legacyCompletion := func() {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, `INSERT INTO github_surplus_checks (installation_id, runner_profile_id, organization_id, generation)
			VALUES ($1, $2, $3, gen_random_uuid()) ON CONFLICT (installation_id, runner_profile_id)
			DO UPDATE SET generation = EXCLUDED.generation, check_after = EXCLUDED.check_after`, inst, profile, org); err != nil {
			t.Fatal(err)
		}
	}
	renameOnly := func() {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, `INSERT INTO github_surplus_checks (installation_id, runner_profile_id, organization_id, generation, trim_surplus)
			VALUES ($1, $2, $3, gen_random_uuid(), false) ON CONFLICT (installation_id, runner_profile_id)
			DO UPDATE SET generation = EXCLUDED.generation,
				trim_surplus = github_surplus_checks.trim_surplus OR EXCLUDED.trim_surplus,
				check_after = CASE WHEN EXCLUDED.trim_surplus THEN EXCLUDED.check_after ELSE github_surplus_checks.check_after END`, inst, profile, org); err != nil {
			t.Fatal(err)
		}
	}
	reset := func() {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, "DELETE FROM github_surplus_checks"); err != nil {
			t.Fatal(err)
		}
	}
	trim := func() bool {
		t.Helper()
		return queryTrim(ctx, t, d)
	}

	// An absent row gets the default from either release's insert.
	legacyCompletion()
	if !trim() {
		t.Fatal("legacy completion on an absent row: trim_surplus = false, want true")
	}
	reset()
	renameOnly()
	if trim() {
		t.Fatal("rename-only on an absent row: trim_surplus = true, want false")
	}
	// A rename-only upsert on a rename-only row keeps its documented behavior.
	renameOnly()
	if trim() {
		t.Fatal("rename-only on a rename-only row: trim_surplus = true, want false")
	}
	// A deferral moves check_after only and keeps the flag.
	if _, err := d.Pool.Exec(ctx, "UPDATE github_surplus_checks SET check_after = now() + interval '1 minute'"); err != nil {
		t.Fatal(err)
	}
	if trim() {
		t.Fatal("deferral: trim_surplus = true, want false")
	}
	// A legacy completion on an existing rename-only row still requests trimming.
	legacyCompletion()
	if !trim() {
		t.Fatal("legacy completion on a rename-only row: trim_surplus = false, want true")
	}
	// A later rename-only upsert does not clear a pending trim request.
	renameOnly()
	if !trim() {
		t.Fatal("rename-only on a trim row: trim_surplus = false, want true")
	}
}

func queryTrim(ctx context.Context, t *testing.T, d *db.DB) bool {
	t.Helper()
	var trim bool
	if err := d.Pool.QueryRow(ctx, "SELECT trim_surplus FROM github_surplus_checks").Scan(&trim); err != nil {
		t.Fatal(err)
	}
	return trim
}
