// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestCreateOrganizationUncertainCommit loses or prevents the COMMIT of
// CreateOrganization and checks that the response matches what PostgreSQL
// stored, so a client retry cannot create a duplicate organization.
func TestCreateOrganizationUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "create-organization-commit-fault"
	for _, tc := range []struct {
		name      string
		mode      dbtest.CommitFaultMode
		wantStore int
	}{
		{name: "lost commit reply returns the committed organization", mode: dbtest.CommitFaultLoseReply, wantStore: 1},
		{name: "connection lost before commit is retryable", mode: dbtest.CommitFaultDropBeforeCommit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := dbtest.NewCommitFault(marker)
			env := testenv.New(t, testenv.WithCommitFault(t, fault))
			ctx := t.Context()
			// The notice marks the CreateOrganization transaction for the fault.
			for _, stmt := range []string{
				`CREATE FUNCTION announce_organization() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
				`CREATE TRIGGER announce_organization AFTER INSERT ON organizations FOR EACH ROW EXECUTE FUNCTION announce_organization()`,
			} {
				if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			alice := env.User("alice")
			fault.Arm(tc.mode)
			resp, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "Acme"}))
			if fault.Fired() != 1 {
				t.Fatalf("faults fired = %d, want 1", fault.Fired())
			}
			var stored int
			var storedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*), coalesce(min(organization_id::text), '') FROM organizations WHERE name = 'Acme'").Scan(&stored, &storedID); err != nil {
				t.Fatal(err)
			}
			if stored != tc.wantStore {
				t.Fatalf("stored organizations = %d, want %d", stored, tc.wantStore)
			}
			if tc.wantStore == 0 {
				wantCode(t, "create organization without commit", err, connect.CodeUnavailable)
				// The retry creates exactly one organization.
				if _, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "Acme"})); err != nil {
					t.Fatalf("retry: %v", err)
				}
				if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations WHERE name = 'Acme'").Scan(&stored); err != nil || stored != 1 {
					t.Fatalf("organizations after retry = %d (%v), want 1", stored, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateOrganization after lost COMMIT reply: %v", err)
			}
			org := resp.Msg.GetOrganization()
			if org.GetOrganizationId() != storedID || org.GetName() != "Acme" || org.GetCallerRole() != sandrunv1.Role_ROLE_OWNER {
				t.Fatalf("response organization = %v, want stored id %q as OWNER", org, storedID)
			}
			got, err := alice.Organization.GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: storedID}))
			if err != nil {
				t.Fatal(err)
			}
			if !got.Msg.GetOrganization().GetCreateTime().AsTime().Equal(org.GetCreateTime().AsTime()) {
				t.Fatalf("create_time differs: created %v, got %v", org.GetCreateTime(), got.Msg.GetOrganization().GetCreateTime())
			}
		})
	}
}
