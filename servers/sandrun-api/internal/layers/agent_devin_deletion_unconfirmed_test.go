// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestAgentDevinWatchResumesAfterUnconfirmedDeletion runs two failed
// organization deletion attempts. The first attempt's final transaction rolls
// back, but no fresh session can confirm that, so the core skips the abort
// callbacks and the agent hook keeps its watcher hold. The link stays marked as
// removing. The second attempt takes over after the link lease expires and ends
// with a confirmed rollback. The Devin watcher must resume on the same hub and
// serve a new session: the first attempt's hold is released because its intent
// is cleared.
func TestAgentDevinWatchResumesAfterUnconfirmedDeletion(t *testing.T) {
	t.Parallel()
	const failure = "sandrun-final-deletion-failure"
	fault := &testenv.SessionCommitFault{BreakSessionsAfterStatement: "DELETE FROM organizations WHERE organization_id"}
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, testenv.WithSessionCommitFault(t, fault))
	w.full()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	// The first two final deletion statements fail. nextval is not rolled back
	// with the failed transaction, so each attempt consumes one value.
	for _, stmt := range []string{
		`CREATE SEQUENCE final_deletion_failures`,
		`CREATE FUNCTION fail_final_deletion() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			IF nextval('final_deletion_failures') <= 2 THEN RAISE EXCEPTION '` + failure + `'; END IF;
			RETURN OLD; END $$`,
		`CREATE TRIGGER fail_final_deletion BEFORE DELETE ON organizations FOR EACH ROW EXECUTE FUNCTION fail_final_deletion()`,
	} {
		if _, err := w.env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	owner := w.env.User(w.org.Owner)
	deleteOrg := func() error {
		_, err := owner.Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID}))
		return err
	}
	state := func() (present, removing bool, intent *string) {
		t.Helper()
		err := w.env.DB.Pool.QueryRow(ctx, `SELECT l.removing, o.deletion_attempt_id::text FROM organizations o
			JOIN ownsand_links l ON l.organization_id = o.organization_id WHERE o.organization_id = $1`, w.org.ID).Scan(&removing, &intent)
		if err != nil {
			t.Fatalf("read the organization and its link: %v", err)
		}
		return true, removing, intent
	}

	// Attempt 1: the final transaction fails and the outcome stays unknown.
	if code := connect.CodeOf(deleteOrg()); code != connect.CodeInternal {
		t.Fatalf("first DeleteOrganization code = %v, want internal", code)
	}
	if _, removing, intent := state(); !removing || intent != nil {
		t.Fatalf("after the unconfirmed attempt: link removing = %t, intent = %v; want a marked link and a cleared intent", removing, intent)
	}
	eventually(t, "the Devin watch to stop", func() bool { return w.devin.Streams() == 0 })
	// The link is still marked, so the watcher stays stopped although the
	// intent is cleared.
	stays(t, "the Devin watch stays stopped while the link is marked", func() bool { return w.devin.Streams() == 0 })

	// Attempt 2 takes over the expired link lease and rolls back with a
	// confirmation session available.
	fault.RepairSessions()
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE ownsand_links SET removal_expires_at = clock_timestamp() - interval '1 second' WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}
	if code := connect.CodeOf(deleteOrg()); code != connect.CodeInternal {
		t.Fatalf("second DeleteOrganization code = %v, want internal", code)
	}
	if _, removing, intent := state(); removing || intent != nil {
		t.Fatalf("after the confirmed rollback: link removing = %t, intent = %v; want an unmarked link and a cleared intent", removing, intent)
	}
	eventually(t, "the Devin watch resumes on the same hub", func() bool { return w.devin.Streams() == 1 })
	w.devin.AddSession("ses-after", true)
	w.requestBySource(t, "ses-after")
}
